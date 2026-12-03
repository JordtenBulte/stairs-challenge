package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	gateCookie   = "stairs_access"
	gateLifetime = 90 * 24 * time.Hour
)

// normalizeCode makes the shared code forgiving: case and surrounding spaces don't matter.
func normalizeCode(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (a *App) codeMatches(given string) bool {
	want := normalizeCode(a.cfg.AccessCode)
	got := normalizeCode(given)
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// gateSignature binds the cookie to the current access code, so changing ACCESS_CODE
// logs everyone out.
func (a *App) gateSignature(expires string) string {
	codeHash := sha256.Sum256([]byte(normalizeCode(a.cfg.AccessCode)))
	mac := hmac.New(sha256.New, a.cfg.SessionSecret)
	mac.Write([]byte("gate|" + expires + "|"))
	mac.Write(codeHash[:])
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *App) setGateCookie(w http.ResponseWriter) {
	exp := time.Now().Add(gateLifetime)
	expStr := strconv.FormatInt(exp.Unix(), 10)
	http.SetCookie(w, &http.Cookie{
		Name:     gateCookie,
		Value:    expStr + "." + a.gateSignature(expStr),
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   a.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) hasGateCookie(r *http.Request) bool {
	c, err := r.Cookie(gateCookie)
	if err != nil {
		return false
	}
	expStr, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(a.gateSignature(expStr)))
}

// unlocked reports whether the visitor may see the leaderboard: either through the cookie,
// or through a ?code= in the link (which also sets the cookie). The ?code= route matters for
// link previews in Teams/Slack, whose bots don't keep cookies.
func (a *App) unlocked(w http.ResponseWriter, r *http.Request) bool {
	if a.hasGateCookie(r) {
		return true
	}
	if code := r.URL.Query().Get("code"); code != "" && a.codeMatches(code) {
		a.setGateCookie(w)
		return true
	}
	return false
}

// requireAdmin protects the admin pages with HTTP Basic Auth.
func (a *App) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(user), []byte(a.cfg.AdminUser)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(pass), []byte(a.cfg.AdminPassword)) == 1
		if !ok || !userOK || !passOK {
			w.Header().Set("WWW-Authenticate", `Basic realm="Reaching for the Stairs admin", charset="UTF-8"`)
			http.Error(w, "Admin login required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
