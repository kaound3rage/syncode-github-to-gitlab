package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"syncode/internal/crypto"
	"syncode/internal/db"
	"syncode/internal/syncengine"
)

//go:embed templates/*.html static/*
var assets embed.FS

type Server struct {
	Store   *db.Store
	Enc     *crypto.Encrypter
	Engine  *syncengine.Engine
	Manager *syncengine.Manager

	Setup   *SetupState
	Limiter *LoginLimiter

	pages map[string]*template.Template
}

func NewServer(store *db.Store, enc *crypto.Encrypter, engine *syncengine.Engine, manager *syncengine.Manager, setup *SetupState) (*Server, error) {
	s := &Server{
		Store:   store,
		Enc:     enc,
		Engine:  engine,
		Manager: manager,
		Setup:   setup,
		Limiter: NewLoginLimiter(),
	}
	if err := s.loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) loadTemplates() error {
	funcs := template.FuncMap{
		"fmtTime": func(t *time.Time) string {
			if t == nil {
				return "-"
			}
			return t.UTC().Format("02 Jan 2006 15:04 UTC")
		},
		"fmtDuration": func(ms int64) string {
			if ms <= 0 {
				return "-"
			}
			d := time.Duration(ms) * time.Millisecond
			if d < time.Second {
				return fmt.Sprintf("%dms", d.Milliseconds())
			}
			if d < time.Minute {
				return fmt.Sprintf("%.1fs", d.Seconds())
			}
			return d.Truncate(time.Second).String()
		},
		"statusLabel": func(s string) string {
			switch s {
			case "success":
				return "Berhasil"
			case "failed":
				return "Gagal"
			case "running":
				return "Berjalan"
			case "canceled":
				return "Dibatalkan"
			default:
				return "Belum pernah"
			}
		},
		"scheduleLabel": func(s string) string {
			switch s {
			case "1h":
				return "Tiap 1 jam"
			case "6h":
				return "Tiap 6 jam"
			case "24h":
				return "Tiap 24 jam"
			default:
				return "Mati"
			}
		},
		"hostOf": func(raw string) string {
			u := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
			if i := strings.IndexByte(u, '/'); i >= 0 {
				return u[:i]
			}
			return u
		},
		"pathOf": func(raw string) string {
			u := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
			if i := strings.IndexByte(u, '/'); i >= 0 {
				return strings.TrimPrefix(u[i:], "/")
			}
			return ""
		},
		"short": func(s string, n int) string {
			if len(s) <= n {
				return s
			}
			return s[:n] + "..."
		},
	}

	pages := map[string][]string{
		"setup":       {"templates/layout.html", "templates/setup.html"},
		"login":       {"templates/layout.html", "templates/login.html"},
		"dashboard":   {"templates/layout.html", "templates/dashboard.html"},
		"repo_form":   {"templates/layout.html", "templates/repo_form.html"},
		"repo_detail": {"templates/layout.html", "templates/repo_detail.html"},
		"job":         {"templates/layout.html", "templates/job.html", "templates/jobs_live.html"},
		"error":       {"templates/layout.html", "templates/error.html"},
	}
	s.pages = make(map[string]*template.Template, len(pages))
	for name, files := range pages {
		t, err := template.New(name).Funcs(funcs).ParseFS(assets, files...)
		if err != nil {
			return fmt.Errorf("parse template %s: %w", name, err)
		}
		s.pages[name] = t
	}
	for _, frag := range []string{"jobs_live", "test_result"} {
		t, err := template.New(frag).Funcs(funcs).ParseFS(assets, "templates/"+frag+".html")
		if err != nil {
			return fmt.Errorf("parse fragment %s: %w", frag, err)
		}
		s.pages[frag] = t
	}
	return nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	staticHandler := http.StripPrefix("/static/", http.FileServer(http.FS(staticFS)))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		staticHandler.ServeHTTP(w, r)
	}))

	mux.HandleFunc("GET /setup", s.handleSetupGet)
	mux.HandleFunc("POST /setup", s.handleSetupPost)
	mux.HandleFunc("GET /login", s.handleLoginGet)
	mux.HandleFunc("POST /login", s.handleLoginPost)
	mux.HandleFunc("POST /logout", s.requireAuth(s.handleLogout))

	mux.HandleFunc("GET /{$}", s.requireAuth(s.handleDashboard))
	mux.HandleFunc("GET /repos/new", s.requireAuth(s.handleRepoNew))
	mux.HandleFunc("POST /repos", s.requireAuth(s.handleRepoCreate))
	mux.HandleFunc("POST /repos/test", s.requireAuth(s.handleRepoTestForm))
	mux.HandleFunc("GET /repos/{id}", s.requireAuth(s.handleRepoDetail))
	mux.HandleFunc("GET /repos/{id}/edit", s.requireAuth(s.handleRepoEdit))
	mux.HandleFunc("POST /repos/{id}/edit", s.requireAuth(s.handleRepoUpdate))
	mux.HandleFunc("POST /repos/{id}/delete", s.requireAuth(s.handleRepoDelete))
	mux.HandleFunc("POST /repos/{id}/sync", s.requireAuth(s.handleRepoSync))
	mux.HandleFunc("POST /repos/{id}/test", s.requireAuth(s.handleRepoTestStored))
	mux.HandleFunc("GET /jobs/{id}", s.requireAuth(s.handleJob))
	mux.HandleFunc("GET /jobs/{id}/live", s.requireAuth(s.handleJobLive))
	mux.HandleFunc("POST /jobs/{id}/cancel", s.requireAuth(s.handleJobCancel))

	return s.securityHeaders(s.csrf(mux))
}

// ---- Middleware ----

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

type ctxKey string

const (
	csrfKey ctxKey = "csrf"
	authKey ctxKey = "auth"
)

const (
	csrfCookieName    = "syncode_csrf"
	sessionCookieName = "syncode_session"
)

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
			r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
		}
		cookie, err := r.Cookie(csrfCookieName)
		var token string
		if err == nil && len(cookie.Value) >= 20 {
			token = cookie.Value
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if token == "" {
				token, err = randomToken(32)
				if err != nil {
					http.Error(w, "internal error", http.StatusInternalServerError)
					return
				}
				setCookie(w, r, csrfCookieName, token, 0)
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrfKey, token)))
			return
		}
		submitted := r.Header.Get("X-CSRF-Token")
		if submitted == "" {
			submitted = r.FormValue("_csrf")
		}
		if token == "" || submitted == "" || subtle.ConstantTimeCompare([]byte(token), []byte(submitted)) != 1 {
			http.Error(w, "CSRF token tidak valid", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrfKey, token)))
	})
}

func csrfFrom(r *http.Request) string {
	v, _ := r.Context().Value(csrfKey).(string)
	return v
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hasAdmin, err := s.Store.HasAdmin()
		if err != nil {
			s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca database")
			return
		}
		if !hasAdmin {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		if !s.hasValidSession(r) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), authKey, true)))
	}
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	if v, ok := r.Context().Value(authKey).(bool); ok {
		return v
	}
	return s.hasValidSession(r)
}

func (s *Server) hasValidSession(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	ok, err := s.Store.SessionValid(sha256Hex(cookie.Value))
	if err != nil || !ok {
		return false
	}
	return true
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) error {
	raw, err := randomToken(32)
	if err != nil {
		return err
	}
	expires := time.Now().Add(7 * 24 * time.Hour)
	if err := s.Store.CreateSession(sha256Hex(raw), expires); err != nil {
		return err
	}
	setCookie(w, r, sessionCookieName, raw, 7*24*60*60)
	return nil
}

// ---- Rendering ----

type Base struct {
	Title         string
	CSRF          string
	Authenticated bool
}

func (s *Server) base(r *http.Request, title string) Base {
	return Base{Title: title, CSRF: csrfFrom(r), Authenticated: s.isAuthenticated(r)}
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, page string, data any, status int) {
	t, ok := s.pages[page]
	if !ok {
		http.Error(w, "template tidak ditemukan", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
	}
	if err := t.ExecuteTemplate(w, "layout", data); err != nil {
		slog.Error("render template", "page", page, "err", err)
	}
}

func (s *Server) renderFragment(w http.ResponseWriter, r *http.Request, name string, data any) {
	t, ok := s.pages[name]
	if !ok {
		http.Error(w, "template tidak ditemukan", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := t.ExecuteTemplate(w, name, data); err != nil {
		slog.Error("render fragment", "name", name, "err", err)
	}
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	data := struct {
		Base
		Code    int
		Message string
	}{Base: s.base(r, "Kesalahan"), Code: status, Message: msg}
	s.render(w, r, "error", data, status)
}

func parseID(r *http.Request) (int64, error) {
	idStr := r.PathValue("id")
	if idStr == "" {
		return 0, errors.New("id kosong")
	}
	var id int64
	_, err := fmt.Sscanf(idStr, "%d", &id)
	if err != nil || id <= 0 {
		return 0, errors.New("id tidak valid")
	}
	return id, nil
}

// ---- Setup state ----

type SetupState struct {
	mu     sync.Mutex
	hash   []byte
	active bool
}

func NewSetupState(needsSetup bool) (*SetupState, string, error) {
	st := &SetupState{}
	if !needsSetup {
		return st, "", nil
	}
	token, err := randomToken(32)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256([]byte(token))
	st.hash = sum[:]
	st.active = true
	return st, token, nil
}

func (s *SetupState) Verify(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || len(s.hash) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare(sum[:], s.hash) == 1
}

func (s *SetupState) Consume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = false
	s.hash = nil
}

// ---- Login limiter ----

type loginAttempt struct {
	failures    int
	lockedUntil time.Time
	last        time.Time
}

type LoginLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginAttempt
}

func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{entries: make(map[string]*loginAttempt)}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func (l *LoginLimiter) Allowed(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.entries[ip]
	if !ok {
		return true
	}
	now := time.Now()
	if !a.lockedUntil.IsZero() && now.Before(a.lockedUntil) {
		return false
	}
	if !a.lockedUntil.IsZero() && now.After(a.lockedUntil) {
		delete(l.entries, ip)
	}
	return true
}

func (l *LoginLimiter) Fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	a, ok := l.entries[ip]
	if !ok {
		a = &loginAttempt{}
		l.entries[ip] = a
	}
	if now.Sub(a.last) > 15*time.Minute {
		a.failures = 0
	}
	a.last = now
	a.failures++
	if a.failures >= 5 {
		a.lockedUntil = now.Add(5 * time.Minute)
		a.failures = 0
	}
	if len(l.entries) > 5000 {
		for k, v := range l.entries {
			if v.lockedUntil.Before(now) && now.Sub(v.last) > 15*time.Minute {
				delete(l.entries, k)
			}
		}
	}
}

func (l *LoginLimiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, ip)
}
