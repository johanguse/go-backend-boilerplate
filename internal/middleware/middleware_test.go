package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

func okHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func TestCSRFOriginMiddleware(t *testing.T) {
	mw := CSRFOrigin([]string{"http://localhost:5173"}, "better-auth.session_token")
	h := mw(http.HandlerFunc(okHandler))

	// GET passes without Origin
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d", rec.Code)
	}

	// Cookie POST without Origin is rejected
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects", nil)
	req.AddCookie(&http.Cookie{Name: "better-auth.session_token", Value: "tok"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cookie POST without Origin expected 403, got %d", rec.Code)
	}

	// Cookie POST with untrusted Origin is rejected
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects", nil)
	req.AddCookie(&http.Cookie{Name: "better-auth.session_token", Value: "tok"})
	req.Header.Set("Origin", "https://evil.example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("untrusted Origin expected 403, got %d", rec.Code)
	}

	// Cookie POST with trusted Origin passes
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects", nil)
	req.AddCookie(&http.Cookie{Name: "better-auth.session_token", Value: "tok"})
	req.Header.Set("Origin", "http://localhost:5173")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("trusted Origin expected 200, got %d", rec.Code)
	}

	// Bearer token POST is exempt
	req = httptest.NewRequest(http.MethodPost, "/api/v1/projects", nil)
	req.Header.Set("Authorization", "Bearer jwt-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Bearer POST expected 200, got %d", rec.Code)
	}

	// Webhook POST is exempt
	req = httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/stripe", nil)
	req.AddCookie(&http.Cookie{Name: "better-auth.session_token", Value: "tok"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook POST expected 200, got %d", rec.Code)
	}
}

func TestTurnstileVerifier(t *testing.T) {
	// Unconfigured -> pass-through
	v := NewTurnstileVerifier("", "")
	rec := httptest.NewRecorder()
	v.Require()(http.HandlerFunc(okHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("unconfigured turnstile expected 200, got %d", rec.Code)
	}

	// Partially configured -> fail closed 503
	vPartial := NewTurnstileVerifier("site-only", "")
	rec = httptest.NewRecorder()
	vPartial.Require()(http.HandlerFunc(okHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("partial turnstile expected 503, got %d", rec.Code)
	}

	// Configured -> mock siteverify server
	var seenRemoteIP string
	mockCF := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		seenRemoteIP = r.FormValue("remoteip")
		if r.FormValue("response") == "good-token" {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": false})
	}))
	defer mockCF.Close()

	vCfg := NewTurnstileVerifier("site-key", "secret-key")
	vCfg.VerifyURL = mockCF.URL
	h := vCfg.Require()(http.HandlerFunc(okHandler))

	// Missing header -> 400
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing token expected 400, got %d", rec.Code)
	}

	// Valid token -> 200 and strips port from RemoteAddr
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "203.0.113.42:54321"
	req.Header.Set("x-captcha-response", "good-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token expected 200, got %d", rec.Code)
	}
	if seenRemoteIP != "203.0.113.42" {
		t.Fatalf("expected remoteip without port '203.0.113.42', got %q", seenRemoteIP)
	}
}

func TestAuthMiddlewareAndAdmin(t *testing.T) {
	secret := "unit-test-secret-key-at-least-32-chars"
	users := map[int64]*models.User{
		1: {ID: 1, Email: "user@example.com", Role: "user", IsActive: true},
		2: {ID: 2, Email: "admin@example.com", Role: "admin", IsActive: true, IsSuperuser: true},
	}
	auth := &AuthMiddleware{
		JWTSecret:  secret,
		CookieName: "session",
		LoadUser: func(_ context.Context, id int64) (*models.User, error) {
			return users[id], nil
		},
	}

	userTok, _ := httpx.IssueJWT(secret, 1, "user@example.com", "user", time.Hour)
	adminTok, _ := httpx.IssueJWT(secret, 2, "admin@example.com", "admin", time.Hour)

	// Unauthenticated -> 401
	rec := httptest.NewRecorder()
	auth.Require(http.HandlerFunc(okHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated expected 401, got %d", rec.Code)
	}

	// Regular user on Require -> 200, on RequireAdmin -> 403
	req := httptest.NewRequest(http.MethodGet, "/admin/stats", nil)
	req.Header.Set("Authorization", "Bearer "+userTok)
	rec = httptest.NewRecorder()
	auth.Require(http.HandlerFunc(okHandler)).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authed user expected 200, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	auth.RequireAdmin(http.HandlerFunc(okHandler)).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin expected 403, got %d", rec.Code)
	}

	// Admin via cookie -> 200
	req = httptest.NewRequest(http.MethodGet, "/admin/stats", nil)
	req.AddCookie(&http.Cookie{Name: "session", Value: adminTok})
	rec = httptest.NewRecorder()
	auth.RequireAdmin(http.HandlerFunc(okHandler)).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin expected 200, got %d", rec.Code)
	}
}
