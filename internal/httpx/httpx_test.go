package httpx

import (
	"testing"
	"time"
)

func TestSafeRedirectPath(t *testing.T) {
	cases := []struct {
		raw      string
		fallback string
		want     string
	}{
		{"/dashboard", "/", "/dashboard"},
		{"/settings/billing?plan=pro", "/", "/settings/billing?plan=pro"},
		{"https://evil.com/phish", "/", "/"},
		{"//evil.com/phish", "/", "/"},
		{`/\evil.com`, "/", "/"},
		{"/\t/evil.com", "/", "/"},
		{"/dashboard\r\nSet-Cookie: a=b", "/", "/"},
		{"", "/home", "/home"},
	}
	for _, tc := range cases {
		if got := SafeRedirectPath(tc.raw, tc.fallback); got != tc.want {
			t.Errorf("SafeRedirectPath(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestPasswordAndJWT(t *testing.T) {
	hash, err := HashPassword("StrongPass123")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !CheckPassword(hash, "StrongPass123") {
		t.Fatal("CheckPassword should succeed for matching password")
	}
	if CheckPassword(hash, "wrong") {
		t.Fatal("CheckPassword should reject wrong password")
	}

	secret := "test-jwt-secret-key-at-least-32-chars"
	tok, err := IssueJWT(secret, 42, "alice@example.com", "admin", time.Hour)
	if err != nil {
		t.Fatalf("IssueJWT failed: %v", err)
	}
	claims, err := VerifyJWT(secret, tok)
	if err != nil {
		t.Fatalf("VerifyJWT failed: %v", err)
	}
	if claims.UserID != 42 || claims.Email != "alice@example.com" || claims.Role != "admin" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if _, err := VerifyJWT("wrong-secret", tok); err == nil {
		t.Fatal("VerifyJWT should reject wrong signing key")
	}
}

func TestOAuthStateSignAndVerify(t *testing.T) {
	secret := "oauth-state-secret-key"
	state, err := SignOAuthState(secret, OAuthStatePayload{
		Provider:   "google",
		RedirectTo: "/dashboard",
		Nonce:      "abc123",
		Exp:        time.Now().Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatalf("SignOAuthState failed: %v", err)
	}
	parsed, err := VerifyOAuthState(secret, state)
	if err != nil {
		t.Fatalf("VerifyOAuthState failed: %v", err)
	}
	if parsed.Provider != "google" || parsed.RedirectTo != "/dashboard" {
		t.Fatalf("unexpected payload: %+v", parsed)
	}
	if _, err := VerifyOAuthState(secret, state+"tampered"); err == nil {
		t.Fatal("expected tampered state to fail verification")
	}

	expired, _ := SignOAuthState(secret, OAuthStatePayload{
		Provider: "github",
		Exp:      time.Now().Add(-1 * time.Minute).Unix(),
	})
	if _, err := VerifyOAuthState(secret, expired); err == nil {
		t.Fatal("expected expired state to fail verification")
	}
}
