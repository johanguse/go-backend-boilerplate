package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/github"
	"golang.org/x/oauth2/google"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

// MountAuthRoutes attaches all authentication, OTP, email, and OAuth endpoints under /api/v1/auth.
func (d *Deps) MountAuthRoutes(r chi.Router) {
	turnstile := d.Turnstile.Require()

	r.Get("/turnstile", d.handleTurnstileConfig)
	r.Get("/oauth/providers", d.handleOAuthProviders)
	r.Get("/social-providers", d.handleSocialProviders)

	r.With(turnstile).Post("/sign-in/email", d.handleSignIn)
	r.With(turnstile).Post("/jwt/login", d.handleSignIn)
	r.With(turnstile).Post("/sign-up/email", d.handleSignUp)
	r.With(turnstile).Post("/register", d.handleSignUp)

	r.Post("/sign-out", d.handleSignOut)
	r.Post("/jwt/logout", d.handleSignOut)
	r.With(d.Auth.Optional).Get("/session", d.handleGetSession)
	r.With(d.Auth.Optional).Get("/get-session", d.handleGetSession)

	r.With(turnstile).Post("/forgot-password", d.handleForgotPassword)
	r.With(turnstile).Post("/reset-password", d.handleResetPassword)
	r.With(d.Auth.Require).Post("/change-password", d.handleChangePassword)

	r.Post("/verify-email", d.handleVerifyEmail)
	r.Post("/verify", d.handleVerifyEmail)
	r.Post("/resend-verification", d.handleRequestVerifyToken)
	r.Post("/request-verify-token", d.handleRequestVerifyToken)

	// Passwordless OTP
	r.With(turnstile).Post("/otp/send", d.handleOTPSend)
	r.Post("/otp/verify", d.handleOTPVerify)

	// Social OAuth
	r.Get("/oauth/{provider}/authorize", d.handleOAuthAuthorize)
	r.Get("/oauth/{provider}/callback", d.handleOAuthCallback)
	r.With(d.Auth.Require).Get("/oauth/connected", d.handleOAuthConnected)
	r.With(d.Auth.Require).Post("/oauth/{provider}/unlink", d.handleOAuthUnlink)
}

func (d *Deps) handleTurnstileConfig(w http.ResponseWriter, _ *http.Request) {
	var siteKey any = nil
	if d.Turnstile.Enabled() {
		siteKey = d.Turnstile.SiteKey
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"siteKey": siteKey})
}

func (d *Deps) handleOAuthProviders(w http.ResponseWriter, _ *http.Request) {
	providers := []map[string]any{}
	if d.Cfg.GoogleClientID != "" && d.Cfg.GoogleClientSecret != "" {
		providers = append(providers, map[string]any{"id": "google", "name": "Google", "enabled": true})
	}
	if d.Cfg.GitHubClientID != "" && d.Cfg.GitHubClientSecret != "" {
		providers = append(providers, map[string]any{"id": "github", "name": "GitHub", "enabled": true})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"providers": providers})
}

func (d *Deps) handleSocialProviders(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"providers": d.Cfg.OAuthProviders()})
}

func (d *Deps) handleSignUp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	name := strings.TrimSpace(body.Name)
	if email == "" || !strings.Contains(email, "@") {
		httpx.WriteError(w, http.StatusBadRequest, "Valid email is required")
		return
	}
	if len(body.Password) < 8 || len(body.Password) > 72 {
		httpx.WriteError(w, http.StatusBadRequest, "Password must be between 8 and 72 characters")
		return
	}
	if name == "" {
		name = strings.Split(email, "@")[0]
	}

	if existing, err := d.loadUserByEmail(r.Context(), email); err == nil && existing != nil {
		httpx.WriteCodedError(w, http.StatusBadRequest, "USER_EXISTS", "A user with this email already exists")
		return
	}

	hash, err := httpx.HashPassword(body.Password)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to hash password")
		return
	}

	user, err := scanUser(d.Pool.QueryRow(r.Context(), `
		INSERT INTO users (email, password_hash, name, role, status, is_active, is_verified)
		VALUES ($1, $2, $3, 'user', 'active', TRUE, FALSE)
		RETURNING `+userSelectCols, email, hash, name))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to create account")
		return
	}

	// Send verification token best-effort
	if token, err := d.createVerificationToken(r.Context(), &user.ID, user.Email, "verify_email", 24*time.Hour); err == nil {
		_ = d.Email.SendVerification(r.Context(), user.Email, token)
	}

	jwtStr, expiresAt, err := d.issueUserSession(w, user)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to issue session")
		return
	}
	d.Activity.Log(r.Context(), &user.ID, nil, "auth.register", "user", fmt.Sprintf("%d", user.ID), "User registered", r, nil)
	httpx.WriteJSON(w, http.StatusCreated, authSessionPayload(user, jwtStr, expiresAt))
}

func (d *Deps) handleSignIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" {
		email = strings.ToLower(strings.TrimSpace(body.Username))
	}
	if email == "" || body.Password == "" {
		httpx.WriteCodedError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid email or password")
		return
	}

	user, err := d.loadUserByEmail(r.Context(), email)
	if err != nil || user == nil || user.PasswordHash == nil || !httpx.CheckPassword(*user.PasswordHash, body.Password) {
		httpx.WriteCodedError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid email or password")
		return
	}
	if !user.IsActive {
		httpx.WriteCodedError(w, http.StatusForbidden, "ACCOUNT_INACTIVE", "Account is inactive")
		return
	}

	jwtStr, expiresAt, err := d.issueUserSession(w, user)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to issue session")
		return
	}
	d.Activity.Log(r.Context(), &user.ID, nil, "auth.login", "user", fmt.Sprintf("%d", user.ID), "User signed in", r, nil)
	httpx.WriteJSON(w, http.StatusOK, authSessionPayload(user, jwtStr, expiresAt))
}

func (d *Deps) handleSignOut(w http.ResponseWriter, _ *http.Request) {
	d.clearSessionCookie(w)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleGetSession(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	if user == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"user": nil, "session": nil})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"user": user,
		"session": map[string]any{
			"userId":    user.ID,
			"expiresAt": time.Now().UTC().Add(time.Duration(d.Cfg.JWTLifetimeSeconds) * time.Second),
		},
	})
}

func (d *Deps) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email != "" {
		if user, err := d.loadUserByEmail(r.Context(), email); err == nil && user != nil && user.IsActive {
			if token, err := d.createVerificationToken(r.Context(), &user.ID, user.Email, "reset_password", time.Hour); err == nil {
				_ = d.Email.SendPasswordReset(r.Context(), user.Email, token)
			}
		}
	}
	// Always non-enumerating response
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "If an account exists for that email, a password reset link has been sent.",
	})
}

func (d *Deps) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
		Password    string `json:"password"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	pw := body.NewPassword
	if pw == "" {
		pw = body.Password
	}
	if strings.TrimSpace(body.Token) == "" {
		httpx.WriteCodedError(w, http.StatusBadRequest, "RESET_PASSWORD_BAD_TOKEN", "Invalid or expired reset token")
		return
	}
	if len(pw) < 8 || len(pw) > 72 {
		httpx.WriteError(w, http.StatusBadRequest, "Password must be between 8 and 72 characters")
		return
	}

	userID, err := d.consumeVerificationToken(r.Context(), body.Token, "reset_password")
	if err != nil {
		httpx.WriteCodedError(w, http.StatusBadRequest, "RESET_PASSWORD_BAD_TOKEN", "Invalid or expired reset token")
		return
	}

	hash, err := httpx.HashPassword(pw)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to hash password")
		return
	}
	_, err = d.Pool.Exec(r.Context(), `UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2`, hash, userID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to update password")
		return
	}
	d.Activity.Log(r.Context(), &userID, nil, "auth.reset_password", "user", fmt.Sprintf("%d", userID), "Password reset completed", r, nil)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Password reset successfully"})
}

func (d *Deps) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if len(body.NewPassword) < 8 || len(body.NewPassword) > 72 {
		httpx.WriteError(w, http.StatusBadRequest, "Password must be between 8 and 72 characters")
		return
	}
	if user.PasswordHash != nil && *user.PasswordHash != "" {
		if !httpx.CheckPassword(*user.PasswordHash, body.CurrentPassword) {
			httpx.WriteCodedError(w, http.StatusBadRequest, "INVALID_PASSWORD", "Current password is incorrect")
			return
		}
	}
	hash, err := httpx.HashPassword(body.NewPassword)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to hash password")
		return
	}
	_, err = d.Pool.Exec(r.Context(), `UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2`, hash, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to update password")
		return
	}
	d.Activity.Log(r.Context(), &user.ID, nil, "auth.change_password", "user", fmt.Sprintf("%d", user.ID), "Password changed", r, nil)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Password updated successfully"})
}

func (d *Deps) handleRequestVerifyToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	_ = httpx.DecodeJSON(r, &body)
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email != "" {
		if user, err := d.loadUserByEmail(r.Context(), email); err == nil && user != nil && !user.IsVerified {
			if token, err := d.createVerificationToken(r.Context(), &user.ID, user.Email, "verify_email", 24*time.Hour); err == nil {
				_ = d.Email.SendVerification(r.Context(), user.Email, token)
			}
		}
	}
	// Non-enumerating response
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "If an unverified account exists for that email, a verification link has been sent.",
	})
}

func (d *Deps) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || strings.TrimSpace(body.Token) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "Verification token is required")
		return
	}
	userID, err := d.consumeVerificationToken(r.Context(), body.Token, "verify_email")
	if err != nil {
		httpx.WriteCodedError(w, http.StatusBadRequest, "VERIFY_BAD_TOKEN", "Invalid or expired verification token")
		return
	}
	if _, err := d.Pool.Exec(r.Context(), `UPDATE users SET is_verified = TRUE, updated_at = NOW() WHERE id = $1`, userID); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to verify email")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Email verified successfully"})
}

func (d *Deps) handleOTPSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" || !strings.Contains(email, "@") {
		httpx.WriteError(w, http.StatusBadRequest, "Valid email is required")
		return
	}
	code, err := httpx.RandomDigits(6)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to generate code")
		return
	}
	var userID *int64
	if user, err := d.loadUserByEmail(r.Context(), email); err == nil && user != nil {
		userID = &user.ID
	}
	// Invalidate prior unexpired OTP codes for this email so codes do not stack.
	_, _ = d.Pool.Exec(r.Context(), `
		UPDATE verification_tokens SET used_at = NOW()
		WHERE email = $1 AND purpose = 'otp_login' AND used_at IS NULL
	`, email)
	if err := d.storeTokenHash(r.Context(), userID, email, httpx.SHA256Hex(email+":"+code), "otp_login", 10*time.Minute); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to store OTP")
		return
	}
	_ = d.Email.SendOTP(r.Context(), email, code)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Verification code sent"})
}

func (d *Deps) handleOTPVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	code := strings.TrimSpace(body.Code)
	if email == "" || len(code) != 6 {
		httpx.WriteError(w, http.StatusBadRequest, "Valid email and 6-digit code are required")
		return
	}

	var tokenID int64
	err := d.Pool.QueryRow(r.Context(), `
		UPDATE verification_tokens
		SET used_at = NOW()
		WHERE id = (
			SELECT id FROM verification_tokens
			WHERE email = $1 AND purpose = 'otp_login' AND token_hash = $2 AND used_at IS NULL AND expires_at > NOW()
			ORDER BY created_at DESC LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING id
	`, email, httpx.SHA256Hex(email+":"+code)).Scan(&tokenID)
	if err != nil {
		httpx.WriteCodedError(w, http.StatusBadRequest, "OTP_INVALID", "Invalid or expired verification code")
		return
	}

	user, err := d.loadUserByEmail(r.Context(), email)
	if errors.Is(err, pgx.ErrNoRows) {
		name := strings.Split(email, "@")[0]
		user, err = scanUser(d.Pool.QueryRow(r.Context(), `
			INSERT INTO users (email, name, role, status, is_active, is_verified)
			VALUES ($1, $2, 'user', 'active', TRUE, TRUE)
			RETURNING `+userSelectCols, email, name))
	} else if err == nil && user != nil {
		if !user.IsActive {
			httpx.WriteCodedError(w, http.StatusForbidden, "ACCOUNT_INACTIVE", "Account is inactive")
			return
		}
		if !user.IsVerified {
			_, _ = d.Pool.Exec(r.Context(), `UPDATE users SET is_verified = TRUE, updated_at = NOW() WHERE id = $1`, user.ID)
			user.IsVerified = true
			user.EmailVerified = true
		}
	}
	if err != nil || user == nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to authenticate user")
		return
	}

	jwtStr, expiresAt, err := d.issueUserSession(w, user)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to issue session")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, authSessionPayload(user, jwtStr, expiresAt))
}

func (d *Deps) oauthConfig(provider string, r *http.Request) (*oauth2.Config, error) {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	callbackURL := fmt.Sprintf("%s://%s/api/v1/auth/oauth/%s/callback", scheme, r.Host, provider)
	switch provider {
	case "google":
		if d.Cfg.GoogleClientID == "" || d.Cfg.GoogleClientSecret == "" {
			return nil, errors.New("google oauth not configured")
		}
		return &oauth2.Config{
			ClientID:     d.Cfg.GoogleClientID,
			ClientSecret: d.Cfg.GoogleClientSecret,
			RedirectURL:  callbackURL,
			Scopes:       []string{"openid", "email", "profile"},
			Endpoint:     google.Endpoint,
		}, nil
	case "github":
		if d.Cfg.GitHubClientID == "" || d.Cfg.GitHubClientSecret == "" {
			return nil, errors.New("github oauth not configured")
		}
		return &oauth2.Config{
			ClientID:     d.Cfg.GitHubClientID,
			ClientSecret: d.Cfg.GitHubClientSecret,
			RedirectURL:  callbackURL,
			Scopes:       []string{"user:email", "read:user"},
			Endpoint:     github.Endpoint,
		}, nil
	default:
		return nil, errors.New("unsupported oauth provider")
	}
}

func (d *Deps) handleOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(chi.URLParam(r, "provider"))
	cfg, err := d.oauthConfig(provider, r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	nonce, _ := httpx.RandomToken(16)
	redirectTo := httpx.SafeRedirectPath(r.URL.Query().Get("redirect_to"), "/")
	state, err := httpx.SignOAuthState(d.Cfg.JWTSecret, httpx.OAuthStatePayload{
		Provider:   provider,
		RedirectTo: redirectTo,
		Nonce:      nonce,
		Exp:        time.Now().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to sign state")
		return
	}
	http.Redirect(w, r, cfg.AuthCodeURL(state, oauth2.AccessTypeOffline), http.StatusFound)
}

func (d *Deps) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(chi.URLParam(r, "provider"))
	failRedirect := func(code string) {
		http.Redirect(w, r, fmt.Sprintf("%s/sign-in?error=%s", d.Cfg.FrontendURL, url.QueryEscape(code)), http.StatusFound)
	}

	if r.URL.Query().Get("error") != "" {
		failRedirect("oauth_denied")
		return
	}
	statePayload, err := httpx.VerifyOAuthState(d.Cfg.JWTSecret, r.URL.Query().Get("state"))
	if err != nil || statePayload.Provider != provider {
		failRedirect("oauth_invalid_state")
		return
	}
	cfg, err := d.oauthConfig(provider, r)
	if err != nil {
		failRedirect("oauth_unconfigured")
		return
	}
	tok, err := cfg.Exchange(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		failRedirect("oauth_exchange_failed")
		return
	}
	profile, err := fetchOAuthProfile(r.Context(), provider, cfg.Client(r.Context(), tok))
	if err != nil || profile.Email == "" {
		failRedirect("oauth_profile_failed")
		return
	}

	user, err := d.upsertOAuthUser(r.Context(), provider, profile, tok)
	if err != nil {
		failRedirect("oauth_login_failed")
		return
	}
	if _, _, err := d.issueUserSession(w, user); err != nil {
		failRedirect("oauth_session_failed")
		return
	}
	target := httpx.SafeRedirectPath(statePayload.RedirectTo, "/")
	http.Redirect(w, r, d.Cfg.FrontendURL+target, http.StatusFound)
}

func (d *Deps) handleOAuthConnected(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	rows, err := d.Pool.Query(r.Context(), `SELECT provider FROM oauth_accounts WHERE user_id = $1`, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to query connected accounts")
		return
	}
	defer rows.Close()
	linked := map[string]bool{}
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			linked[p] = true
		}
	}
	var connected []map[string]any
	for _, p := range d.Cfg.OAuthProviders() {
		connected = append(connected, map[string]any{"provider": p, "connected": linked[p]})
	}
	for p := range linked {
		found := false
		for _, cp := range d.Cfg.OAuthProviders() {
			if cp == p {
				found = true
				break
			}
		}
		if !found {
			connected = append(connected, map[string]any{"provider": p, "connected": true})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"connected":    connected,
		"has_password": user.PasswordHash != nil && *user.PasswordHash != "",
	})
}

func (d *Deps) handleOAuthUnlink(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	provider := strings.ToLower(chi.URLParam(r, "provider"))

	var count int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM oauth_accounts WHERE user_id = $1`, user.ID).Scan(&count)
	hasPassword := user.PasswordHash != nil && *user.PasswordHash != ""
	if !hasPassword && count <= 1 {
		httpx.WriteError(w, http.StatusBadRequest, "Cannot unlink your only sign-in method without setting a password first")
		return
	}

	tag, err := d.Pool.Exec(r.Context(), `DELETE FROM oauth_accounts WHERE user_id = $1 AND provider = $2`, user.ID, provider)
	if err != nil || tag.RowsAffected() == 0 {
		httpx.WriteError(w, http.StatusNotFound, "Connected provider not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

type oauthProfile struct {
	ProviderID string
	Email      string
	Name       string
	Image      string
}

func fetchOAuthProfile(ctx context.Context, provider string, client *http.Client) (*oauthProfile, error) {
	switch provider {
	case "google":
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/oauth2/v2/userinfo", nil)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		var g struct {
			ID      string `json:"id"`
			Email   string `json:"email"`
			Name    string `json:"name"`
			Picture string `json:"picture"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&g); err != nil {
			return nil, err
		}
		return &oauthProfile{ProviderID: g.ID, Email: strings.ToLower(g.Email), Name: g.Name, Image: g.Picture}, nil
	case "github":
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		var gh struct {
			ID        int64  `json:"id"`
			Email     string `json:"email"`
			Name      string `json:"name"`
			Login     string `json:"login"`
			AvatarURL string `json:"avatar_url"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&gh); err != nil {
			return nil, err
		}
		name := gh.Name
		if name == "" {
			name = gh.Login
		}
		email := strings.ToLower(gh.Email)
		if email == "" {
			emailReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user/emails", nil)
			if eResp, err := client.Do(emailReq); err == nil {
				defer func() { _ = eResp.Body.Close() }()
				var emails []struct {
					Email    string `json:"email"`
					Primary  bool   `json:"primary"`
					Verified bool   `json:"verified"`
				}
				if json.NewDecoder(eResp.Body).Decode(&emails) == nil {
					for _, e := range emails {
						if e.Primary && e.Verified {
							email = strings.ToLower(e.Email)
							break
						}
					}
				}
			}
		}
		return &oauthProfile{ProviderID: fmt.Sprintf("%d", gh.ID), Email: email, Name: name, Image: gh.AvatarURL}, nil
	default:
		return nil, errors.New("unsupported provider")
	}
}

func (d *Deps) upsertOAuthUser(ctx context.Context, provider string, p *oauthProfile, tok *oauth2.Token) (*models.User, error) {
	var userID int64
	err := d.Pool.QueryRow(ctx, `
		SELECT user_id FROM oauth_accounts WHERE provider = $1 AND provider_user_id = $2
	`, provider, p.ProviderID).Scan(&userID)

	var user *models.User
	if err == nil {
		user, err = LoadUserByID(d.Pool)(ctx, userID)
		if err != nil {
			return nil, err
		}
	} else {
		user, err = d.loadUserByEmail(ctx, p.Email)
		if errors.Is(err, pgx.ErrNoRows) {
			name := p.Name
			if name == "" {
				name = strings.Split(p.Email, "@")[0]
			}
			var img *string
			if p.Image != "" {
				img = &p.Image
			}
			user, err = scanUser(d.Pool.QueryRow(ctx, `
				INSERT INTO users (email, name, role, status, is_active, is_verified, image)
				VALUES ($1, $2, 'user', 'active', TRUE, TRUE, $3)
				RETURNING `+userSelectCols, p.Email, name, img))
			if err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
	}

	_, err = d.Pool.Exec(ctx, `
		INSERT INTO oauth_accounts (user_id, provider, provider_user_id, provider_email, access_token, refresh_token, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (provider, provider_user_id) DO UPDATE
		SET access_token = EXCLUDED.access_token, refresh_token = COALESCE(EXCLUDED.refresh_token, oauth_accounts.refresh_token),
		    expires_at = EXCLUDED.expires_at, updated_at = NOW()
	`, user.ID, provider, p.ProviderID, p.Email, tok.AccessToken, tok.RefreshToken, tok.Expiry)
	return user, err
}

func (d *Deps) issueUserSession(w http.ResponseWriter, user *models.User) (string, time.Time, error) {
	ttl := time.Duration(d.Cfg.JWTLifetimeSeconds) * time.Second
	jwtStr, err := httpx.IssueJWT(d.Cfg.JWTSecret, user.ID, user.Email, user.Role, ttl)
	if err != nil {
		return "", time.Time{}, err
	}
	d.setSessionCookie(w, jwtStr)
	return jwtStr, time.Now().UTC().Add(ttl), nil
}

func authSessionPayload(user *models.User, token string, expiresAt time.Time) map[string]any {
	return map[string]any{
		"user":         user,
		"access_token": token,
		"token_type":   "bearer",
		"session": map[string]any{
			"userId":    user.ID,
			"token":     token,
			"expiresAt": expiresAt,
		},
	}
}

func (d *Deps) createVerificationToken(ctx context.Context, userID *int64, email, purpose string, ttl time.Duration) (string, error) {
	raw, err := httpx.RandomToken(32)
	if err != nil {
		return "", err
	}
	if err := d.storeTokenHash(ctx, userID, email, httpx.SHA256Hex(raw), purpose, ttl); err != nil {
		return "", err
	}
	return raw, nil
}

func (d *Deps) storeTokenHash(ctx context.Context, userID *int64, email, hash, purpose string, ttl time.Duration) error {
	_, err := d.Pool.Exec(ctx, `
		INSERT INTO verification_tokens (user_id, email, token_hash, purpose, expires_at)
		VALUES ($1, $2, $3, $4, $5)
	`, userID, email, hash, purpose, time.Now().UTC().Add(ttl))
	return err
}

func (d *Deps) consumeVerificationToken(ctx context.Context, rawToken, purpose string) (int64, error) {
	var userID *int64
	err := d.Pool.QueryRow(ctx, `
		UPDATE verification_tokens
		SET used_at = NOW()
		WHERE id = (
			SELECT id FROM verification_tokens
			WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > NOW()
			ORDER BY created_at DESC LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING user_id
	`, httpx.SHA256Hex(rawToken), purpose).Scan(&userID)
	if err != nil || userID == nil {
		return 0, errors.New("invalid or expired token")
	}
	return *userID, nil
}
