package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// One console user (CONSOLE_ADMIN_USER / CONSOLE_ADMIN_PASSWORD_HASH), a signed session
// cookie (HttpOnly, SameSite=Strict, 12 h), and a custom header on every API call so a
// form on another site cannot drive the console.

const cookieName = "sc_console"
const sessionTTL = 12 * time.Hour

func (a *App) sign(payload string) string {
	m := hmac.New(sha256.New, a.Cfg.SessionKey)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *App) newSession(w http.ResponseWriter, user string) {
	exp := time.Now().Add(sessionTTL).Unix()
	payload := base64.RawURLEncoding.EncodeToString([]byte(user)) + "." + strconv.FormatInt(exp, 10)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: payload + "." + a.sign(payload), Path: "/",
		HttpOnly: true, Secure: a.Cfg.SecureCookies, SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
}

func (a *App) sessionUser(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return ""
	}
	payload := parts[0] + "." + parts[1]
	if subtle.ConstantTimeCompare([]byte(a.sign(payload)), []byte(parts[2])) != 1 {
		return ""
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return ""
	}
	u, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ""
	}
	return string(u)
}

// requireAuth guards the API: a valid session, and X-Console: 1 on every request.
func (a *App) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Console") != "1" {
			writeErr(w, http.StatusForbidden, "missing X-Console header")
			return
		}
		if a.sessionUser(r) == "" {
			writeErr(w, http.StatusUnauthorized, "sign in")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Failed sign-ins: at most 5 per address per 15 minutes.
type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

var loginLimit = &limiter{hits: map[string][]time.Time{}}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" { // nginx-proxy sets it
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func (l *limiter) blocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := time.Now().Add(-15 * time.Minute)
	keep := l.hits[ip][:0]
	for _, t := range l.hits[ip] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	l.hits[ip] = keep
	return len(keep) >= 5
}

func (l *limiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hits[ip] = append(l.hits[ip], time.Now())
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Console") != "1" {
		writeErr(w, http.StatusForbidden, "missing X-Console header")
		return
	}
	ip := clientIP(r)
	if loginLimit.blocked(ip) {
		writeErr(w, http.StatusTooManyRequests, "Too many failed sign-ins; try again in 15 minutes.")
		return
	}
	var in struct{ Username, Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	hash := a.adminHash()
	if hash == "" {
		writeErr(w, http.StatusConflict, "Set the console password first.")
		return
	}
	userOK := subtle.ConstantTimeCompare([]byte(in.Username), []byte(a.Cfg.AdminUser)) == 1
	pwOK := bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) == nil
	if !userOK || !pwOK {
		loginLimit.fail(ip)
		writeErr(w, http.StatusUnauthorized, "Wrong username or password.")
		return
	}
	a.newSession(w, in.Username)
	writeJSON(w, http.StatusOK, map[string]string{"user": in.Username})
}

// ── First sign-in ───────────────────────────────────────────────────────────
//
// With no CONSOLE_ADMIN_PASSWORD_HASH in console.env, the console's password is set by
// whoever opens it first (16 Dec 2026): POST /api/setup stores its bcrypt hash in
// CONSOLE_HOME/admin-password.hash (mode 600) and signs them in. From then on it is an
// ordinary sign-in, and /api/setup refuses. To start over, delete that file and restart.

// AdminHashFile holds the password set at first sign-in.
const AdminHashFile = "admin-password.hash"

var adminMu sync.RWMutex

func (a *App) adminHash() string {
	adminMu.RLock()
	defer adminMu.RUnlock()
	return a.Cfg.AdminHash
}

// LoadAdminHash reads the password set at first sign-in ("" when there is none yet).
func LoadAdminHash(home string) string {
	b, err := os.ReadFile(filepath.Join(home, AdminHashFile))
	if err != nil {
		return ""
	}
	if h := strings.TrimSpace(string(b)); strings.HasPrefix(h, "$2") {
		return h
	}
	return ""
}

func (a *App) handleSetupState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"needed": a.adminHash() == "", "user": a.Cfg.AdminUser})
}

func (a *App) handleSetup(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Console") != "1" {
		writeErr(w, http.StatusForbidden, "missing X-Console header")
		return
	}
	var in struct{ Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if len([]rune(in.Password)) < 12 {
		writeErr(w, http.StatusBadRequest, "Use at least 12 characters.")
		return
	}
	adminMu.Lock()
	defer adminMu.Unlock()
	if a.Cfg.AdminHash != "" {
		writeErr(w, http.StatusConflict, "The console password is already set; sign in.")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), 12)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.WriteFile(filepath.Join(a.Cfg.Home, AdminHashFile), append(hash, '\n'), 0o600); err != nil {
		writeErr(w, http.StatusInternalServerError, "Could not save the password: "+err.Error())
		return
	}
	a.Cfg.AdminHash = string(hash)
	a.newSession(w, a.Cfg.AdminUser)
	writeJSON(w, http.StatusOK, map[string]string{"user": a.Cfg.AdminUser})
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: a.Cfg.SecureCookies, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
