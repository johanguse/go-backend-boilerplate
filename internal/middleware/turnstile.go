package middleware

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
)

const defaultTurnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

// TurnstileVerifier validates Cloudflare Turnstile tokens when configured.
type TurnstileVerifier struct {
	SiteKey    string
	SecretKey  string
	VerifyURL  string
	HTTPClient *http.Client
}

// NewTurnstileVerifier constructs a TurnstileVerifier with safe defaults.
func NewTurnstileVerifier(siteKey, secretKey string) *TurnstileVerifier {
	return &TurnstileVerifier{
		SiteKey:    strings.TrimSpace(siteKey),
		SecretKey:  strings.TrimSpace(secretKey),
		VerifyURL:  defaultTurnstileVerifyURL,
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	}
}

// Enabled reports whether both site and secret keys are configured.
func (v *TurnstileVerifier) Enabled() bool {
	return v.SiteKey != "" && v.SecretKey != ""
}

// PartiallyConfigured reports when only one of siteKey/secretKey is set (fail-closed).
func (v *TurnstileVerifier) PartiallyConfigured() bool {
	return (v.SiteKey != "") != (v.SecretKey != "")
}

// Verify validates a token against Cloudflare siteverify.
func (v *TurnstileVerifier) Verify(ctx context.Context, token, remoteIP string) (bool, error) {
	if !v.Enabled() {
		return true, nil
	}
	form := url.Values{}
	form.Set("secret", v.SecretKey)
	form.Set("response", token)
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.VerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := v.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	var result struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false, err
	}
	return result.Success, nil
}

// Require returns HTTP middleware enforcing Turnstile on public auth endpoints.
func (v *TurnstileVerifier) Require() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if v.PartiallyConfigured() {
				httpx.WriteCodedError(w, http.StatusServiceUnavailable, "CAPTCHA_MISCONFIGURED", "Security check is misconfigured")
				return
			}
			if !v.Enabled() {
				next.ServeHTTP(w, r)
				return
			}
			token := strings.TrimSpace(r.Header.Get("x-captcha-response"))
			if token == "" {
				httpx.WriteCodedError(w, http.StatusBadRequest, "CAPTCHA_REQUIRED", "Security check is required")
				return
			}
			remoteIP := r.RemoteAddr
			if host, _, err := net.SplitHostPort(remoteIP); err == nil {
				remoteIP = host
			}
			ok, err := v.Verify(r.Context(), token, remoteIP)
			if err != nil || !ok {
				httpx.WriteCodedError(w, http.StatusBadRequest, "CAPTCHA_FAILED", "Security check verification failed")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
