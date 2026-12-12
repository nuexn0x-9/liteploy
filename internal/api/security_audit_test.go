package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/liteploy/liteploy/internal/application"
)

func TestAPI_RedactsSecrets(t *testing.T) {
	srv, cookies, _ := newAuthedTestServer(t)

	app := &application.Application{
		ID:            "app-sec-1",
		Name:          "secret-app",
		Port:          8080,
		WebhookSecret: "whsec-super-secret-value",
		Source: application.Source{
			Type:        application.SourceGit,
			GitURL:      "https://github.com/example/private-repo",
			GitBranch:   "main",
			GitAuthType: "token",
			GitToken:    "ghp_secret_token_123456",
			GitSSHKey:   "-----BEGIN OPENSSH PRIVATE KEY-----\nsecret",
			RegistryAuth: &application.RegistryAuth{
				ServerAddress: "ghcr.io",
				Username:      "bot",
				Password:      "registry-secret-pw",
			},
		},
	}
	if err := srv.appSvc.Create(context.Background(), app); err != nil {
		t.Fatalf("Create app: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/applications/app-sec-1", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/applications/app-sec-1 = %d, want 200", rec.Code)
	}

	var got application.Application
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.WebhookSecret != "" || got.Source.GitToken != "" || got.Source.GitSSHKey != "" {
		t.Fatalf("secret fields leaked in API response: %+v", got)
	}
	if got.Source.RegistryAuth == nil || got.Source.RegistryAuth.Password != "" {
		t.Fatalf("registry password leaked or missing RegistryAuth metadata: %+v", got.Source.RegistryAuth)
	}
	if got.Source.RegistryAuth.Username != "bot" {
		t.Fatalf("non-secret registry username missing: %q", got.Source.RegistryAuth.Username)
	}

	// Verify list endpoint also redacts.
	reqList := httptest.NewRequest(http.MethodGet, "/api/applications", nil)
	for _, c := range cookies {
		reqList.AddCookie(c)
	}
	recList := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recList, reqList)
	if strings.Contains(recList.Body.String(), "whsec-super-secret-value") ||
		strings.Contains(recList.Body.String(), "ghp_secret_token_123456") ||
		strings.Contains(recList.Body.String(), "registry-secret-pw") {
		t.Fatalf("list endpoint leaked secrets")
	}
}

func TestSecurity_HeadersAndStaticCache(t *testing.T) {
	srv, _, _ := newAuthedTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	for _, hdr := range []string{
		"X-Content-Type-Options",
		"X-Frame-Options",
		"Referrer-Policy",
		"Permissions-Policy",
		"Content-Security-Policy",
		"Strict-Transport-Security",
	} {
		if rec.Header().Get(hdr) == "" {
			t.Errorf("missing security header %s", hdr)
		}
	}

	staticReq := httptest.NewRequest(http.MethodGet, "/static/css/app.css", nil)
	staticRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(staticRec, staticReq)
	if staticRec.Code != http.StatusOK {
		t.Fatalf("GET /static/css/app.css = %d, want 200", staticRec.Code)
	}
	if !strings.Contains(staticRec.Header().Get("Cache-Control"), "max-age=") {
		t.Errorf("expected Cache-Control header on static asset, got %q", staticRec.Header().Get("Cache-Control"))
	}
}

func TestSecurity_LoginRateLimit(t *testing.T) {
	srv, _, _ := newAuthedTestServer(t)

	var lastCode int
	for i := 0; i < 12; i++ {
		form := url.Values{"username": {"admin"}, "password": {"wrongpass"}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.RemoteAddr = "203.0.113.55:12345"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		lastCode = rec.Code
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests after burst, got %d", lastCode)
	}
}

func TestSecurity_PasswordChangeInvalidatesOldSession(t *testing.T) {
	srv, oldCookies, csrf := newAuthedTestServer(t)

	form := url.Values{
		"_csrf":            {csrf},
		"old_password":     {"adminpass123"},
		"new_password":     {"newSecurePass999"},
		"confirm_password": {"newSecurePass999"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings/password", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range oldCookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("POST /settings/password = %d, want 302", rec.Code)
	}
	newCookies := rec.Result().Cookies()
	if len(newCookies) == 0 {
		t.Fatal("expected refreshed session cookies after password change")
	}

	// Old session must now be rejected.
	oldAPI := httptest.NewRequest(http.MethodGet, "/api/applications", nil)
	for _, c := range oldCookies {
		oldAPI.AddCookie(c)
	}
	oldRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(oldRec, oldAPI)
	if oldRec.Code != http.StatusUnauthorized {
		t.Fatalf("old session should be invalidated after password change, got %d", oldRec.Code)
	}

	// New session must succeed.
	newAPI := httptest.NewRequest(http.MethodGet, "/api/applications", nil)
	for _, c := range newCookies {
		newAPI.AddCookie(c)
	}
	newRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(newRec, newAPI)
	if newRec.Code != http.StatusOK {
		t.Fatalf("new session should be valid after password change, got %d", newRec.Code)
	}
}

func TestSecurity_APICSRFOriginAndMediaTypeGuards(t *testing.T) {
	srv, cookies, _ := newAuthedTestServer(t)
	body := `{"name":"csrf-test","port":8080,"source":{"type":"image","image_ref":"nginx:alpine"}}`

	// Cross-site Sec-Fetch-Site rejected.
	req1 := httptest.NewRequest(http.MethodPost, "/api/applications", strings.NewReader(body))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Sec-Fetch-Site", "cross-site")
	for _, c := range cookies {
		req1.AddCookie(c)
	}
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Sec-Fetch-Site: cross-site, got %d", rec1.Code)
	}

	// Cross-origin Origin rejected.
	req2 := httptest.NewRequest(http.MethodPost, "/api/applications", strings.NewReader(body))
	req2.Host = "liteploy.example.com"
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Origin", "https://evil.example.com")
	for _, c := range cookies {
		req2.AddCookie(c)
	}
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin Origin, got %d", rec2.Code)
	}

	// Non-JSON Content-Type rejected.
	req3 := httptest.NewRequest(http.MethodPost, "/api/applications", strings.NewReader(body))
	req3.Header.Set("Content-Type", "text/plain")
	for _, c := range cookies {
		req3.AddCookie(c)
	}
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for text/plain Content-Type, got %d", rec3.Code)
	}
}
