package handlers

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/johanguse/go-backend-boilerplate/internal/config"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

func TestUploadFolderAndKeyAccessScoping(t *testing.T) {
	regularUser := &models.User{ID: 7, Role: "user"}
	adminUser := &models.User{ID: 1, Role: "admin", IsSuperuser: true}

	// Default and scoped subfolder for regular user
	if got, ok := sanitizeUploadFolder("", regularUser); !ok || got != "uploads/user-7" {
		t.Fatalf("empty folder = (%q, %v), want (uploads/user-7, true)", got, ok)
	}
	if got, ok := sanitizeUploadFolder("docs/invoices", regularUser); !ok || got != "uploads/user-7/docs/invoices" {
		t.Fatalf("subfolder = (%q, %v), want (uploads/user-7/docs/invoices, true)", got, ok)
	}
	if got, ok := sanitizeUploadFolder("uploads/user-7/avatars", regularUser); !ok || got != "uploads/user-7/avatars" {
		t.Fatalf("already-scoped folder = (%q, %v), want (uploads/user-7/avatars, true)", got, ok)
	}

	// Traversal attempts must be rejected
	for _, bad := range []string{"../user-1", `uploads\user-1`, "docs/../../secret"} {
		if got, ok := sanitizeUploadFolder(bad, regularUser); ok {
			t.Errorf("sanitizeUploadFolder(%q) unexpectedly succeeded with %q", bad, got)
		}
	}

	// Object key access checks (prevent cross-tenant IDOR)
	if !canAccessUploadKey("uploads/user-7/file.png", regularUser) {
		t.Error("expected user 7 to access own upload key")
	}
	for _, denied := range []string{
		"uploads/user-8/file.png",
		"avatars/user-1/pic.png",
		"logos/org-1/logo.png",
		"uploads/user-7/../user-8/file.png",
		"/uploads/user-7/file.png",
		`uploads/user-7\file.png`,
		"",
	} {
		if canAccessUploadKey(denied, regularUser) {
			t.Errorf("regular user should NOT access key %q", denied)
		}
	}

	// Admin can access valid keys across prefixes, but still not traversal keys
	if !canAccessUploadKey("uploads/user-8/file.png", adminUser) {
		t.Error("expected admin to access valid user upload key")
	}
	if canAccessUploadKey("uploads/../secret", adminUser) {
		t.Error("admin should still be blocked from path traversal keys")
	}
}

func TestIsSameOriginURLAndAppendQueryParams(t *testing.T) {
	base := "https://app.example.com"
	allowed := []string{
		"https://app.example.com/settings/billing",
		"https://app.example.com/settings?tab=plans",
		"HTTPS://APP.EXAMPLE.COM/dashboard",
	}
	for _, u := range allowed {
		if !isSameOriginURL(u, base) {
			t.Errorf("expected %q to match base %q", u, base)
		}
	}

	rejected := []string{
		"",
		"https://app.example.com.evil.com/billing",
		"https://app.example.com@evil.com/billing",
		"http://app.example.com/billing",
		"https://evil.com/billing",
		"/relative/path",
	}
	for _, u := range rejected {
		if isSameOriginURL(u, base) {
			t.Errorf("expected %q to be rejected for base %q", u, base)
		}
	}

	if got := appendQueryParams("https://app.example.com/billing", "success=true"); got != "https://app.example.com/billing?success=true" {
		t.Errorf("appendQueryParams without query = %q", got)
	}
	if got := appendQueryParams("https://app.example.com/billing?org=1", "success=true"); got != "https://app.example.com/billing?org=1&success=true" {
		t.Errorf("appendQueryParams with existing query = %q", got)
	}
}

func TestSessionCookieSameSiteParity(t *testing.T) {
	for _, tc := range []struct {
		env          string
		wantSecure   bool
		wantSameSite http.SameSite
	}{
		{"development", false, http.SameSiteLaxMode},
		{"production", true, http.SameSiteNoneMode},
	} {
		t.Run(tc.env, func(t *testing.T) {
			d := &Deps{Cfg: &config.Config{
				Environment:        tc.env,
				SessionCookieName:  "better-auth.session_token",
				JWTLifetimeSeconds: 3600,
			}}

			setRec := httptest.NewRecorder()
			d.setSessionCookie(setRec, "jwt-token")
			setCookies := setRec.Result().Cookies()
			if len(setCookies) != 1 {
				t.Fatalf("expected 1 Set-Cookie, got %d", len(setCookies))
			}

			clearRec := httptest.NewRecorder()
			d.clearSessionCookie(clearRec)
			clearCookies := clearRec.Result().Cookies()
			if len(clearCookies) != 1 {
				t.Fatalf("expected 1 clear Set-Cookie, got %d", len(clearCookies))
			}

			for label, c := range map[string]*http.Cookie{"set": setCookies[0], "clear": clearCookies[0]} {
				if c.Secure != tc.wantSecure {
					t.Errorf("%s cookie Secure = %v, want %v", label, c.Secure, tc.wantSecure)
				}
				if c.SameSite != tc.wantSameSite {
					t.Errorf("%s cookie SameSite = %v, want %v", label, c.SameSite, tc.wantSameSite)
				}
				if !c.HttpOnly {
					t.Errorf("%s cookie expected HttpOnly=true", label)
				}
			}
			if clearCookies[0].MaxAge != -1 {
				t.Errorf("clear cookie MaxAge = %d, want -1", clearCookies[0].MaxAge)
			}
		})
	}
}

func TestFiscalWebhookFailClosedAndSignatureValidation(t *testing.T) {
	// Fail-closed when FiscalWebhookSecret is empty
	dUnconfigured := &Deps{Cfg: &config.Config{FiscalEnabled: true, FiscalWebhookSecret: ""}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fiscal/webhook", bytes.NewBufferString(`{"id":"inv_1","status":"authorized"}`))
	dUnconfigured.handleFiscalWebhook(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when secret unset, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Configured secret rejects missing/invalid signature with 401
	secret := "fiscal-webhook-secret"
	d := &Deps{Cfg: &config.Config{FiscalEnabled: true, FiscalWebhookSecret: secret}}
	body := []byte(`{"id":"inv_1","status":"authorized"}`)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/fiscal/webhook", bytes.NewReader(body))
	req.Header.Set("X-Webhook-Signature", "sha256=deadbeef")
	d.handleFiscalWebhook(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", rec.Code)
	}

	// Valid signature with malformed JSON returns 400
	badJSON := []byte(`{not-json`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(badJSON)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/fiscal/webhook", bytes.NewReader(badJSON))
	req.Header.Set("X-Webhook-Signature", sig)
	d.handleFiscalWebhook(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed JSON, got %d", rec.Code)
	}
}
