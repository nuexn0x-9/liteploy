package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/liteploy/liteploy/internal/storage"
)

var testSecret = []byte("aaaabbbbccccddddeeeeffffgggghhhh") // 32 bytes

func newTestService(t *testing.T) *Service {
	t.Helper()
	svc, err := NewService(testSecret, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestHashAndCheckPassword(t *testing.T) {
	hash, err := HashPassword("securepassword123")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword("securepassword123", hash) {
		t.Error("CheckPassword returned false for correct password")
	}
	if CheckPassword("wrongpassword", hash) {
		t.Error("CheckPassword returned true for wrong password")
	}
}

func TestHashPasswordTooShort(t *testing.T) {
	_, err := HashPassword("short")
	if err == nil {
		t.Error("HashPassword should fail for password < 8 chars")
	}
}

func TestSessionRoundTrip(t *testing.T) {
	svc := newTestService(t)

	// Create session.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if err := svc.CreateSession(rec, req, "user-001", "admin"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Extract cookie from response.
	resp := rec.Result()
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("session cookie not set")
	}

	// Validate session.
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.AddCookie(sessionCookie)
	data, err := svc.ValidateSession(req2)
	if err != nil {
		t.Fatalf("ValidateSession: %v", err)
	}
	if data.UserID != "user-001" || data.Username != "admin" {
		t.Errorf("session data mismatch: %+v", data)
	}
}

func TestSessionTamper(t *testing.T) {
	svc := newTestService(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	svc.CreateSession(rec, req, "user-001", "admin")

	resp := rec.Result()
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			// Tamper with the value.
			c.Value = c.Value[:len(c.Value)-4] + "XXXX"
			req2 := httptest.NewRequest(http.MethodGet, "/", nil)
			req2.AddCookie(c)
			_, err := svc.ValidateSession(req2)
			if err == nil {
				t.Error("ValidateSession should fail for tampered cookie")
			}
		}
	}
}

func TestCSRFValidation(t *testing.T) {
	svc := newTestService(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	svc.CreateSession(rec, req, "user-001", "admin")

	resp := rec.Result()
	var session *SessionData
	var csrfToken string
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			req2 := httptest.NewRequest(http.MethodPost, "/", nil)
			req2.AddCookie(c)
			data, _ := svc.ValidateSession(req2)
			session = data
		}
		if c.Name == csrfCookieName {
			csrfToken = c.Value
		}
	}
	if session == nil {
		t.Fatal("could not get session")
	}

	// Valid CSRF.
	req3 := httptest.NewRequest(http.MethodPost, "/", nil)
	req3.Header.Set(csrfHeaderName, csrfToken)
	if err := svc.ValidateCSRF(req3, session); err != nil {
		t.Errorf("ValidateCSRF failed for correct token: %v", err)
	}

	// Invalid CSRF.
	req4 := httptest.NewRequest(http.MethodPost, "/", nil)
	req4.Header.Set(csrfHeaderName, "wrong-token")
	if err := svc.ValidateCSRF(req4, session); err == nil {
		t.Error("ValidateCSRF should fail for wrong token")
	}
}

func TestShortSecret(t *testing.T) {
	_, err := NewService([]byte("short"), time.Hour, nil)
	if err == nil {
		t.Error("NewService should fail with short secret")
	}
}

func TestUserStore_ResetPassword(t *testing.T) {
	dir := t.TempDir()
	store, _ := storage.New(dir)
	us, err := NewUserStore(store, nil)
	if err != nil {
		t.Fatalf("NewUserStore: %v", err)
	}

	// Create admin
	if err := us.CreateAdmin("admin", "originalPass123"); err != nil {
		t.Fatalf("CreateAdmin: %v", err)
	}

	// Reset password directly
	if err := us.ResetPassword("admin", "newSecretPass999"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}

	// Verify old password fails
	if _, err := us.Authenticate("admin", "originalPass123"); err == nil {
		t.Error("old password should fail after reset")
	}

	// Verify new password succeeds
	u, err := us.Authenticate("admin", "newSecretPass999")
	if err != nil {
		t.Fatalf("new password should succeed: %v", err)
	}
	if u.Username != "admin" {
		t.Errorf("expected username admin, got %q", u.Username)
	}
}

func TestRefreshSessionPreservesCSRF(t *testing.T) {
	svc := newTestService(t)

	// Session with less than half lifetime remaining (maxAge=1h -> 10m left) should refresh and preserve CSRF token.
	oldSession := &SessionData{
		Version:   sessionVersion,
		UserID:    "user-001",
		Username:  "admin",
		IssuedAt:  time.Now().UTC().Add(-50 * time.Minute),
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		CSRFToken: "keep-same-csrf-token",
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")

	if err := svc.RefreshSession(rec, req, oldSession); err != nil {
		t.Fatalf("RefreshSession: %v", err)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatalf("expected 2 refreshed cookies, got %d", len(cookies))
	}

	var refreshed *SessionData
	for _, c := range cookies {
		if c.Name == sessionCookieName {
			if !c.Secure {
				t.Error("expected Secure=true when X-Forwarded-Proto is https")
			}
			r2 := httptest.NewRequest(http.MethodGet, "/", nil)
			r2.AddCookie(c)
			var err error
			refreshed, err = svc.ValidateSession(r2)
			if err != nil {
				t.Fatalf("ValidateSession on refreshed cookie: %v", err)
			}
		}
	}
	if refreshed == nil {
		t.Fatal("missing refreshed session cookie")
	}
	if refreshed.CSRFToken != oldSession.CSRFToken {
		t.Errorf("CSRFToken changed on refresh: got %q, want %q", refreshed.CSRFToken, oldSession.CSRFToken)
	}
	if !refreshed.ExpiresAt.After(oldSession.ExpiresAt) {
		t.Errorf("expected ExpiresAt to be extended: old=%v, new=%v", oldSession.ExpiresAt, refreshed.ExpiresAt)
	}
}

