package web

import (
	"log/slog"
	"net/http"
	"strings"

	"syncode/internal/crypto"
)

type setupData struct {
	Base
	Error string
}

func (s *Server) handleSetupGet(w http.ResponseWriter, r *http.Request) {
	hasAdmin, err := s.Store.HasAdmin()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca database")
		return
	}
	if hasAdmin {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, r, "setup", setupData{Base: s.base(r, "Setup Admin")}, http.StatusOK)
}

func (s *Server) handleSetupPost(w http.ResponseWriter, r *http.Request) {
	hasAdmin, err := s.Store.HasAdmin()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca database")
		return
	}
	if hasAdmin {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	renderErr := func(msg string, status int) {
		s.render(w, r, "setup", setupData{Base: s.base(r, "Setup Admin"), Error: msg}, status)
	}
	if !s.Setup.Verify(r.FormValue("setup_token")) {
		renderErr("Token setup tidak valid atau sudah pernah dipakai. Lihat log aplikasi untuk token terbaru.", http.StatusBadRequest)
		return
	}
	password := r.FormValue("password")
	confirm := r.FormValue("password_confirm")
	if len(password) < 10 {
		renderErr("Password minimal 10 karakter.", http.StatusBadRequest)
		return
	}
	if password != confirm {
		renderErr("Konfirmasi password tidak sama.", http.StatusBadRequest)
		return
	}
	hash, err := crypto.HashPassword(password)
	if err != nil {
		renderErr("Gagal memproses password.", http.StatusInternalServerError)
		return
	}
	if err := s.Store.CreateAdmin(hash); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "constraint") {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		slog.Error("create admin", "err", err)
		renderErr("Gagal membuat akun admin.", http.StatusInternalServerError)
		return
	}
	s.Setup.Consume()
	if err := s.createSession(w, r); err != nil {
		slog.Error("create session", "err", err)
		renderErr("Admin dibuat, tetapi gagal membuat sesi. Silakan login.", http.StatusInternalServerError)
		return
	}
	slog.Info("admin awal dibuat")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type loginData struct {
	Base
	Error string
}

func (s *Server) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	hasAdmin, err := s.Store.HasAdmin()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca database")
		return
	}
	if !hasAdmin {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if s.hasValidSession(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, "login", loginData{Base: s.base(r, "Masuk")}, http.StatusOK)
}

func (s *Server) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	hasAdmin, err := s.Store.HasAdmin()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca database")
		return
	}
	if !hasAdmin {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	ip := clientIP(r)
	if !s.Limiter.Allowed(ip) {
		data := loginData{Base: s.base(r, "Masuk"), Error: "Terlalu banyak percobaan login. Coba lagi dalam beberapa menit."}
		s.render(w, r, "login", data, http.StatusTooManyRequests)
		return
	}
	password := r.FormValue("password")
	stored, err := s.Store.GetAdminHash()
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca database")
		return
	}
	if stored == "" || !crypto.VerifyPassword(password, stored) {
		s.Limiter.Fail(ip)
		data := loginData{Base: s.base(r, "Masuk"), Error: "Password salah."}
		s.render(w, r, "login", data, http.StatusUnauthorized)
		return
	}
	s.Limiter.Reset(ip)
	if err := s.createSession(w, r); err != nil {
		slog.Error("create session", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membuat sesi")
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		_ = s.Store.DeleteSession(sha256Hex(cookie.Value))
	}
	setCookie(w, r, sessionCookieName, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
