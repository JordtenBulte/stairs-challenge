// Package app wires HTTP routes, auth and templates.
package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"stairs-challenge/internal/config"
	"stairs-challenge/internal/store"
	"stairs-challenge/web"
)

type App struct {
	cfg   *config.Config
	db    *store.Store
	pages map[string]*template.Template
}

func New(cfg *config.Config, db *store.Store) (http.Handler, error) {
	a := &App{cfg: cfg, db: db, pages: map[string]*template.Template{}}
	if err := a.loadTemplates(); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()

	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /static/", cacheFor(24*time.Hour, http.StripPrefix("/static/", http.FileServerFS(static))))

	// Public (behind the shared access code)
	mux.HandleFunc("GET /{$}", a.leaderboard)
	mux.HandleFunc("POST /unlock", a.unlock)
	mux.HandleFunc("GET /leaderboard.png", a.leaderboardPNG)

	// Ops
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /cron/keepalive", a.keepalive)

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
	admin.HandleFunc("GET /admin/floors", a.adminFloors)
	admin.HandleFunc("POST /admin/floors", a.adminSaveFloors)
	admin.HandleFunc("POST /admin/floors/defaults", a.adminSaveDefaultFloors)
	mux.Handle("/admin", a.requireAdmin(admin))
	mux.Handle("/admin/", a.requireAdmin(admin))

	// Reject cross-site form posts (CSRF): browsers resend Basic Auth credentials automatically.
	csrf := http.NewCrossOriginProtection()
	return securityHeaders(csrf.Handler(mux)), nil
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; "+
				"form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func cacheFor(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(d.Seconds())))
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------- templates

func (a *App) loadTemplates() error {
	funcs := template.FuncMap{
		"ago":       a.ago,
		"localTime": func(t time.Time) string { return t.In(a.cfg.Location).Format("Mon 2 Jan, 15:04") },
		"inputTime": a.inputTime,
		"initials":  initials,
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
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	http.Redirect(w, r, path+sep+q.Encode(), http.StatusSeeOther)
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

func (a *App) keepalive(w http.ResponseWriter, r *http.Request) {
	if a.cfg.CronSecret == "" || r.Header.Get("Authorization") != "Bearer "+a.cfg.CronSecret {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := a.db.Ping(ctx); err != nil {
		a.serverError(w, r, err)
		return
	}
	fmt.Fprintln(w, "ok")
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
