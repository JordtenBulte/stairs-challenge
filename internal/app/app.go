// Package app wires HTTP routes, auth and templates.
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"stairs-challenge/internal/config"
	"stairs-challenge/internal/fun"
	"stairs-challenge/internal/notify"
	"stairs-challenge/internal/storage"
	"stairs-challenge/internal/store"
	"stairs-challenge/web"
)

type App struct {
	cfg   *config.Config
	db    *store.Store
	files storage.Storage // proof photos and videos
	pages map[string]*template.Template
	teams *notify.Teams // nil when Teams messages are off

	// static is a short hash of the static files. Their URLs carry it (?v=…), so after a
	// deploy browsers never mix a new page with an old cached style sheet or script.
	static string
}

func New(cfg *config.Config, db *store.Store) (http.Handler, error) {
	a := &App{cfg: cfg, db: db, pages: map[string]*template.Template{}}
	var err error
	if a.static, err = staticVersion(); err != nil {
		return nil, err
	}
	if err := a.loadTemplates(); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()

	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", cacheFor(time.Hour, http.StripPrefix("/static/", http.FileServerFS(static))))

	if cfg.TeamsWebhookURL != "" {
		a.teams = notify.NewTeams(cfg.TeamsWebhookURL)
		db.SetNotify(true)
	}

	if cfg.SupabaseURL != "" {
		a.files = storage.NewSupabase(cfg.SupabaseURL, cfg.SupabaseServiceKey, db.Pool())
	} else {
		local := storage.NewLocal(cfg.ProofDir, cfg.SessionSecret)
		a.files = local
		mux.Handle(local.Prefix(), local.Handler())
		slog.Warn("SUPABASE_URL not set: proof files are kept in a local folder (development only)", "dir", cfg.ProofDir)
	}

	// Public (behind the shared access code)
	mux.HandleFunc("GET /{$}", a.leaderboard)
	mux.HandleFunc("POST /unlock", a.unlock)
	mux.HandleFunc("GET /leaderboard.png", a.leaderboardPNG)

	// Contestants (personal login link → cookie)
	mux.HandleFunc("GET /login/{token}", a.login)
	mux.HandleFunc("GET /me", a.requireContestant(a.myPage))
	mux.HandleFunc("GET /me/climbs/new", a.requireContestant(a.myClimbForm))
	mux.HandleFunc("GET /me/climbs/{id}/edit", a.requireContestant(a.myClimbForm))
	mux.HandleFunc("POST /me/climbs", a.requireContestant(a.mySaveClimb))
	mux.HandleFunc("POST /me/climbs/{id}", a.requireContestant(a.mySaveClimb))
	mux.HandleFunc("POST /me/climbs/{id}/delete", a.requireContestant(a.myDeleteClimb))
	mux.HandleFunc("POST /me/uploads", a.requireContestant(a.myUpload))
	mux.HandleFunc("GET /me/proof/{path...}", a.requireContestant(a.myProof))
	mux.HandleFunc("POST /me/notifications", a.requireContestant(a.mySaveNotify))

	// Ops
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /cron/keepalive", a.keepalive)
	mux.HandleFunc("GET /cron/notify", a.cronNotify)

	// Admin (Basic Auth)
	admin := http.NewServeMux()
	admin.HandleFunc("GET /admin", a.adminDashboard)
	admin.HandleFunc("POST /admin/climbs", a.adminAddClimb)
	admin.HandleFunc("GET /admin/climbs/{id}/edit", a.adminEditClimb)
	admin.HandleFunc("POST /admin/climbs/{id}", a.adminUpdateClimb)
	admin.HandleFunc("POST /admin/climbs/{id}/delete", a.adminDeleteClimb)
	admin.HandleFunc("GET /admin/contestants", a.adminContestants)
	admin.HandleFunc("POST /admin/contestants", a.adminAddContestant)
	admin.HandleFunc("GET /admin/contestants/{id}/edit", a.adminEditContestant)
	admin.HandleFunc("POST /admin/contestants/{id}", a.adminUpdateContestant)
	admin.HandleFunc("POST /admin/contestants/{id}/active", a.adminSetActive)
	admin.HandleFunc("POST /admin/contestants/{id}/link", a.adminLoginLink)
	admin.HandleFunc("GET /admin/review", a.adminReview)
	admin.HandleFunc("POST /admin/review/approve", a.adminApprove)
	admin.HandleFunc("POST /admin/review/{id}/reject", a.adminReject)
	admin.HandleFunc("GET /admin/proof/{path...}", a.adminProof)
	admin.HandleFunc("GET /admin/floors", a.adminFloors)
	admin.HandleFunc("POST /admin/floors", a.adminSaveFloors)
	admin.HandleFunc("POST /admin/floors/defaults", a.adminSaveDefaultFloors)
	admin.HandleFunc("POST /admin/floors/height", a.adminSaveHeight)
	admin.HandleFunc("GET /admin/messages", a.adminMessages)
	admin.HandleFunc("POST /admin/messages", a.adminSaveMessages)
	admin.HandleFunc("POST /admin/messages/test", a.adminTestMessage)
	admin.HandleFunc("POST /admin/messages/send", a.adminSendMessages)
	admin.HandleFunc("GET /admin/holidays", a.adminHolidays)
	admin.HandleFunc("POST /admin/holidays", a.adminAddHoliday)
	admin.HandleFunc("POST /admin/holidays/{date}/delete", a.adminDeleteHoliday)
	mux.Handle("/admin", a.requireAdmin(admin))
	mux.Handle("/admin/", a.requireAdmin(admin))

	// Reject cross-site form posts (CSRF): browsers resend Basic Auth credentials automatically.
	csrf := http.NewCrossOriginProtection()
	return securityHeaders(a.files.Origin(), csrf.Handler(mux)), nil
}

// securityHeaders sets the usual headers. filesOrigin is where proof files are uploaded to and
// shown from (Supabase Storage), or empty when this server serves them itself.
func securityHeaders(filesOrigin string, next http.Handler) http.Handler {
	csp := "default-src 'self'; img-src 'self' data: blob: " + filesOrigin + "; media-src 'self' blob: " + filesOrigin +
		"; connect-src 'self' " + filesOrigin + "; style-src 'self' 'unsafe-inline'; script-src 'self'; " +
		"form-action 'self'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

// cacheFor sets how long browsers keep static files. Versioned URLs (?v=…) change with every
// deploy that changes the files, so those can be kept for good.
func cacheFor(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(d.Seconds())))
		}
		next.ServeHTTP(w, r)
	})
}

// staticVersion hashes every static file, for cache-busting URLs.
func staticVersion() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(web.FS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web.FS, p)
		if err != nil {
			return err
		}
		io.WriteString(h, p)
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:10], err
}

// ---------------------------------------------------------------- templates

func (a *App) loadTemplates() error {
	funcs := template.FuncMap{
		"ago":       a.ago,
		"asset":     func(name string) string { return "/static/" + name + "?v=" + a.static },
		"localTime": func(t time.Time) string { return t.In(a.cfg.Location).Format("Mon 2 Jan, 15:04") },
		"inputTime": a.inputTime,
		"takenTime": func(t *time.Time) string {
			if t == nil {
				return ""
			}
			return t.In(a.cfg.Location).Format("Mon 2 Jan, 15:04:05")
		},
		"isoTime": func(t *time.Time) string {
			if t == nil {
				return ""
			}
			return t.In(a.cfg.Location).Format(time.RFC3339)
		},
		"since":  func(t time.Time) string { return a.ago(&t) },
		"metres": fun.Metres,
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
		"mb": func(b int64) string { return fmt.Sprintf("%.0f MB", float64(b)/1e6) },
		"firstName": func(name string) string {
			if f := strings.Fields(name); len(f) > 0 {
				return f[0]
			}
			return name
		},
		"initials": initials,
		"pct": func(v, max int) int {
			if max <= 0 {
				return 0
			}
			return int(math.Round(float64(v) * 100 / float64(max)))
		},
		"plural": func(n int, one, many string) string {
			if n == 1 {
				return one
			}
			return many
		},
	}
	pages, err := fs.Glob(web.FS, "templates/pages/*.html")
	if err != nil {
		return err
	}
	for _, p := range pages {
		name := strings.TrimSuffix(strings.TrimPrefix(p, "templates/pages/"), ".html")
		t, err := template.New("").Funcs(funcs).ParseFS(web.FS, "templates/layout.html", p)
		if err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}
		a.pages[name] = t
	}
	return nil
}

func (a *App) render(w http.ResponseWriter, status int, page string, data map[string]any) {
	t, ok := a.pages[page]
	if !ok {
		http.Error(w, "unknown page "+page, http.StatusInternalServerError)
		return
	}
	if _, admin := data["Nav"]; admin {
		if n, err := a.db.PendingCount(context.Background()); err == nil {
			data["PendingCount"] = n
		}
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		slog.Error("render", "page", page, "err", err)
		http.Error(w, "Something went wrong rendering this page.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

// serverError logs the real error and shows a friendly message.
func (a *App) serverError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	http.Error(w, "Something went wrong. Please try again in a moment.", http.StatusInternalServerError)
}

// redirectWith sends the admin back to a page with a flash message (?ok= or ?err=).
func (a *App) redirectWith(w http.ResponseWriter, r *http.Request, path string, err error, okMsg string) {
	q := url.Values{}
	switch {
	case err == nil:
		q.Set("ok", okMsg)
	case errors.Is(err, store.ErrUser):
		q.Set("err", err.Error())
	default:
		slog.Error("admin action failed", "path", r.URL.Path, "err", err)
		q.Set("err", "Something went wrong — nothing was saved.")
	}
	path, frag, _ := strings.Cut(path, "#") // the message goes before any #fragment
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	if frag != "" {
		frag = "#" + frag
	}
	http.Redirect(w, r, path+sep+q.Encode()+frag, http.StatusSeeOther)
}

func flash(r *http.Request) map[string]any {
	return map[string]any{"Ok": r.URL.Query().Get("ok"), "Err": r.URL.Query().Get("err")}
}

func (a *App) baseURL(r *http.Request) string {
	if a.cfg.BaseURL != "" {
		return a.cfg.BaseURL
	}
	scheme := "https"
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		scheme = p
	} else if r.TLS == nil {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// cronAuthorized checks the "Authorization: Bearer <CRON_SECRET>" header of scheduled calls.
func (a *App) cronAuthorized(w http.ResponseWriter, r *http.Request) bool {
	want := "Bearer " + a.cfg.CronSecret
	if a.cfg.CronSecret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(want)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (a *App) keepalive(w http.ResponseWriter, r *http.Request) {
	if !a.cronAuthorized(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := a.db.Ping(ctx); err != nil {
		a.serverError(w, r, err)
		return
	}
	removed, err := a.cleanupFiles(ctx)
	if err != nil {
		slog.Error("proof cleanup", "err", err)
	}
	if err := a.db.CleanupNotifications(ctx); err != nil {
		slog.Error("message cleanup", "err", err)
	}
	fmt.Fprintf(w, "ok, removed %d unused proof files\n", removed)
}

// cleanupFiles deletes files that no climb uses: uploads for climbs that were never sent, and
// files whose deletion after review failed. Files younger than a day are left alone, as someone
// may still be filling in the form.
func (a *App) cleanupFiles(ctx context.Context) (int, error) {
	objs, err := a.files.List(ctx)
	if err != nil {
		return 0, err
	}
	live, err := a.db.LiveProofPaths(ctx)
	if err != nil {
		return 0, err
	}
	var unused []string
	for _, o := range objs {
		if !live[o.Path] && time.Since(o.Created) > 24*time.Hour {
			unused = append(unused, o.Path)
		}
	}
	return len(unused), a.files.Delete(ctx, unused)
}

// deleteFiles removes proof files after review or withdrawal. A failure is only logged: the
// daily cleanup tries again.
func (a *App) deleteFiles(ctx context.Context, paths []string) {
	var keep []string
	for _, p := range paths {
		if p != "" {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		return
	}
	if err := a.files.Delete(ctx, keep); err != nil {
		slog.Error("delete proof files", "paths", keep, "err", err)
	}
}

// ---------------------------------------------------------------- helpers

const inputTimeLayout = "2006-01-02T15:04" // <input type="datetime-local">

func (a *App) inputTime(t time.Time) string { return t.In(a.cfg.Location).Format(inputTimeLayout) }

func (a *App) ago(t *time.Time) string {
	if t == nil {
		return "no climbs yet"
	}
	d := time.Since(*t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		h := int(d.Hours())
		return fmt.Sprintf("%d hour%s ago", h, map[bool]string{true: "", false: "s"}[h == 1])
	case d < 7*24*time.Hour:
		days := int(d.Hours() / 24)
		if days == 1 {
			return "yesterday"
		}
		return fmt.Sprintf("%d days ago", days)
	default:
		return t.In(a.cfg.Location).Format("2 Jan")
	}
}

func initials(name string) string {
	parts := strings.Fields(name)
	var out []rune
	for _, p := range parts {
		r := []rune(p)
		out = append(out, r[0])
		if len(out) == 2 {
			break
		}
	}
	return strings.ToUpper(string(out))
}
