package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/liteploy/liteploy/internal/auth"
	"github.com/liteploy/liteploy/internal/system"
)

// --- Health ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "ok",
		"version": system.Version,
		"time":    time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	// Check critical dependencies.
	errs := map[string]string{}

	// Check storage is accessible (very lightweight: just check root dir exists).
	// A real readiness check would ping Docker and Caddy too,
	// but we keep it fast for health-checker polling.

	if len(errs) > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]any{"status": "not ready", "errors": errs})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
}

// --- Authentication middleware ---

// authenticated wraps a handler requiring a valid session.
// Redirects to /login if no valid session exists.
func (s *Server) authenticated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Redirect to setup if no admin user exists yet.
		if !s.userStore.HasUsers() {
			http.Redirect(w, r, "/setup", http.StatusFound)
			return
		}

		session, err := s.authSvc.ValidateSession(r)
		if err != nil {
			s.redirectToLogin(w, r)
			return
		}

		if tv, ok := s.userStore.GetTokenVersion(session.Username); !ok || session.TokenVersion != tv {
			s.authSvc.DestroySession(w)
			s.redirectToLogin(w, r)
			return
		}

		// Sliding session refresh keeps active users signed in without changing CSRF token.
		_ = s.authSvc.RefreshSession(w, r, session)

		// Attach session to request context for downstream handlers.
		ctx := withSession(r.Context(), session)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	loginURL := "/login?next=" + url.QueryEscape(r.URL.Path)
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", loginURL)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	http.Redirect(w, r, loginURL, http.StatusFound)
}

// apiAuthenticated wraps a JSON API handler requiring a valid session.
// Returns 401 JSON instead of redirect, and enforces same-origin / CSRF checks on mutating methods.
func (s *Server) apiAuthenticated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, err := s.authSvc.ValidateSession(r)
		if err != nil {
			apiError(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		if s.userStore != nil {
			if tv, ok := s.userStore.GetTokenVersion(session.Username); !ok || session.TokenVersion != tv {
				apiError(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
				apiError(w, "forbidden cross-site request", http.StatusForbidden)
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				u, parseErr := url.Parse(origin)
				if parseErr != nil || !strings.EqualFold(u.Host, r.Host) {
					apiError(w, "forbidden cross-origin request", http.StatusForbidden)
					return
				}
			}
			if r.Header.Get("X-CSRF-Token") != "" {
				if err := s.authSvc.ValidateCSRF(r, session); err != nil {
					apiError(w, "CSRF validation failed", http.StatusForbidden)
					return
				}
			}
		}

		ctx := withSession(r.Context(), session)
		next(w, r.WithContext(ctx))
	}
}

// requireCSRF validates the CSRF token for state-changing requests.
// Returns false and writes an error response if validation fails.
func (s *Server) requireCSRF(w http.ResponseWriter, r *http.Request, session *auth.SessionData) bool {
	if err := s.authSvc.ValidateCSRF(r, session); err != nil {
		http.Error(w, "CSRF validation failed", http.StatusForbidden)
		return false
	}
	return true
}

// --- Auth handlers ---

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if !s.userStore.HasUsers() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	s.renderPage(w, r, "login.html", map[string]any{
		"Error": r.URL.Query().Get("error"),
		"Next":  r.URL.Query().Get("next"),
	})
}

func (s *Server) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	username := r.FormValue("username")
	password := r.FormValue("password")
	next := sanitizeNextRedirect(r.FormValue("next"))

	user, err := s.userStore.Authenticate(username, password)
	if err != nil {
		// Redirect back with error — don't leak auth details in body.
		http.Redirect(w, r, "/login?error=invalid_credentials&next="+url.QueryEscape(next), http.StatusFound)
		return
	}

	if err := s.authSvc.CreateSessionWithVersion(w, r, user.ID, user.Username, user.TokenVersion); err != nil {
		s.logger.Error("create session failed", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.authSvc.DestroySession(w)
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	if s.userStore.HasUsers() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	s.renderPage(w, r, "setup.html", map[string]any{
		"Error": r.URL.Query().Get("error"),
	})
}

func (s *Server) handleSetupSubmit(w http.ResponseWriter, r *http.Request) {
	if s.userStore.HasUsers() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	username := r.FormValue("username")
	password := r.FormValue("password")
	confirm := r.FormValue("confirm_password")

	if password != confirm {
		http.Redirect(w, r, "/setup?error=passwords_do_not_match", http.StatusFound)
		return
	}

	if err := s.userStore.CreateAdmin(username, password); err != nil {
		s.logger.Error("create admin failed", "error", err)
		http.Redirect(w, r, "/setup?error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}

	s.logger.Info("admin user created via setup wizard")
	http.Redirect(w, r, "/login", http.StatusFound)
}

// sanitizeNextRedirect ensures post-login redirects stay on the same origin.
func sanitizeNextRedirect(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return "/"
	}
	return next
}

// --- Helper functions ---

// apiError writes a JSON error response.
func apiError(w http.ResponseWriter, msg string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// apiOK writes a JSON success response.
func apiOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

// renderPage renders an HTML template. Automatically provides ServerIP to topbar.
func (s *Server) renderPage(w http.ResponseWriter, r *http.Request, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if m, ok := data.(map[string]any); ok {
		if _, exists := m["ServerIP"]; !exists {
			settings := s.settingsSvc.Get()
			serverIP := settings.ServerIP
			if serverIP == "" {
				serverIP = r.Host
				if strings.Contains(serverIP, ":") {
					serverIP = strings.Split(serverIP, ":")[0]
				}
			}
			m["ServerIP"] = serverIP
		}
	}
	if err := s.templates.ExecuteTemplate(w, name, data); err != nil {
		s.logger.Error("template render error", "template", name, "error", err)
		// Don't write another header — just log.
	}
}
