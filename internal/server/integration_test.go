package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/johanguse/go-backend-boilerplate/internal/config"
	"github.com/johanguse/go-backend-boilerplate/internal/db"
	"github.com/johanguse/go-backend-boilerplate/internal/handlers"
	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/services"
)

type integrationEnv struct {
	t      *testing.T
	pool   *pgxpool.Pool
	router http.Handler
	cfg    *config.Config
}

// newIntegrationEnv connects to TEST_DATABASE_URL, runs migrations, and resets
// mutable test tables (preserving seeded subscription_plans).
// When TEST_DATABASE_URL is unset, the test skips cleanly so unit-only CI stays fast.
func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("skipping Postgres integration test: set TEST_DATABASE_URL to run")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect TEST_DATABASE_URL: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test DB: %v", err)
	}

	// Clean user/tenant tables while preserving seeded subscription_plans.
	_, err = pool.Exec(ctx, `
		TRUNCATE TABLE
			activity_logs,
			stripe_webhook_events,
			fiscal_nfse_invoices,
			fiscal_tax_info,
			ai_analytics_queries,
			ai_content_generations,
			ai_content_templates,
			billing_history,
			organization_subscriptions,
			projects,
			invitations,
			team_members,
			teams,
			organization_members,
			organizations,
			verification_tokens,
			oauth_accounts,
			users
		RESTART IDENTITY CASCADE
	`)
	if err != nil {
		t.Fatalf("truncate test tables: %v", err)
	}

	cfg := &config.Config{
		Environment:         "development",
		FrontendURL:         "http://localhost:5173",
		AllowedOrigin:       []string{"http://localhost:5173"},
		JWTSecret:           "integration-test-jwt-secret-32-chars!!",
		JWTLifetimeSeconds:  3600,
		SessionCookieName:   "better-auth.session_token",
		FiscalEnabled:       true,
		FiscalWebhookSecret: "test-fiscal-webhook-secret",
		MCPEnabled:          true,
	}

	deps := &handlers.Deps{
		Cfg:  cfg,
		Pool: pool,
		Auth: &middleware.AuthMiddleware{
			JWTSecret:  cfg.JWTSecret,
			CookieName: cfg.SessionCookieName,
			LoadUser:   handlers.LoadUserByID(pool),
		},
		Turnstile: middleware.NewTurnstileVerifier("", ""),
		Email:     services.NewEmailService(services.SMTPConfig{}, "noreply@example.com", "", cfg.FrontendURL),
		Activity:  &services.ActivityService{Pool: pool},
		AI:        services.NewAIService("", "", "", 1024),
	}

	return &integrationEnv{
		t:      t,
		pool:   pool,
		router: New(cfg, deps),
		cfg:    cfg,
	}
}

func (e *integrationEnv) doJSON(method, path string, body any, token string, cookies []*http.Cookie, extraHeaders map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode JSON (%d %s): %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

func (e *integrationEnv) registerUser(email, password, name string) (int64, string, []*http.Cookie) {
	e.t.Helper()
	rec := e.doJSON(http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    email,
		"password": password,
		"name":     name,
	}, "", nil, nil)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("register %s expected 201, got %d: %s", email, rec.Code, rec.Body.String())
	}
	payload := decodeMap(e.t, rec)
	token, _ := payload["access_token"].(string)
	userMap, _ := payload["user"].(map[string]any)
	userID := int64(userMap["id"].(float64))
	return userID, token, rec.Result().Cookies()
}

func TestIntegrationAuthProfileAndSecurity(t *testing.T) {
	env := newIntegrationEnv(t)

	// Health check reports connected Postgres
	rec := env.doJSON(http.MethodGet, "/health", nil, "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health expected 200, got %d", rec.Code)
	}
	health := decodeMap(t, rec)
	if health["database"] != "connected" {
		t.Fatalf("expected database=connected, got %+v", health)
	}

	// Password > 72 chars returns 400 (not 500 bcrypt error)
	rec = env.doJSON(http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "longpass@example.com",
		"password": strings.Repeat("a", 80),
		"name":     "Long Pass",
	}, "", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("password >72 chars expected 400, got %d: %s", rec.Code, rec.Body.String())
	}

	// Register Alice
	aliceID, aliceToken, aliceCookies := env.registerUser("alice@example.com", "Password123!", "Alice")

	// Duplicate email returns 400 USER_EXISTS
	rec = env.doJSON(http.MethodPost, "/api/v1/auth/register", map[string]any{
		"email":    "alice@example.com",
		"password": "Password123!",
		"name":     "Alice Dup",
	}, "", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate signup expected 400, got %d", rec.Code)
	}

	// Cookie session works on GET /api/v1/auth/session
	rec = env.doJSON(http.MethodGet, "/api/v1/auth/session", nil, "", aliceCookies, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/session expected 200, got %d", rec.Code)
	}
	sess := decodeMap(t, rec)
	if sess["user"] == nil {
		t.Fatalf("expected authenticated session user, got %+v", sess)
	}

	// CSRF blocks cookie-authenticated PATCH with disallowed Origin
	rec = env.doJSON(http.MethodPatch, "/api/v1/me", map[string]any{"name": "Hacked"}, "", aliceCookies, map[string]string{
		"Origin": "https://evil.example.com",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CSRF disallowed origin expected 403, got %d", rec.Code)
	}

	// Bearer JWT profile update & onboarding
	rec = env.doJSON(http.MethodPatch, "/api/v1/me", map[string]any{"company": "Acme", "job_title": "CTO"}, aliceToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/me expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	me := decodeMap(t, rec)
	if me["company"] != "Acme" || me["job_title"] != "CTO" {
		t.Fatalf("unexpected profile update: %+v", me)
	}

	rec = env.doJSON(http.MethodPost, "/api/v1/onboarding/complete", map[string]any{}, aliceToken, nil, nil)
	if rec.Code != http.StatusOK || decodeMap(t, rec)["onboarding_completed"] != true {
		t.Fatalf("onboarding complete failed: %d %s", rec.Code, rec.Body.String())
	}

	// OTP single-use & inactive account enforcement
	ctx := t.Context()
	otpCode := "123456"
	_, err := env.pool.Exec(ctx, `
		INSERT INTO verification_tokens (user_id, email, token_hash, purpose, expires_at)
		VALUES ($1, 'alice@example.com', $2, 'otp_login', NOW() + INTERVAL '10 minutes')
	`, aliceID, httpx.SHA256Hex("alice@example.com:"+otpCode))
	if err != nil {
		t.Fatalf("seed OTP: %v", err)
	}

	// First OTP verify succeeds
	rec = env.doJSON(http.MethodPost, "/api/v1/auth/otp/verify", map[string]any{
		"email": "alice@example.com",
		"code":  otpCode,
	}, "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first OTP verify expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	// Replay of same OTP fails
	rec = env.doJSON(http.MethodPost, "/api/v1/auth/otp/verify", map[string]any{
		"email": "alice@example.com",
		"code":  otpCode,
	}, "", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("OTP replay expected 400, got %d", rec.Code)
	}

	// Deactivated user must be blocked on OTP login (403 ACCOUNT_INACTIVE)
	_, err = env.pool.Exec(ctx, `UPDATE users SET is_active = FALSE WHERE id = $1`, aliceID)
	if err != nil {
		t.Fatalf("deactivate user: %v", err)
	}
	_, err = env.pool.Exec(ctx, `
		INSERT INTO verification_tokens (user_id, email, token_hash, purpose, expires_at)
		VALUES ($1, 'alice@example.com', $2, 'otp_login', NOW() + INTERVAL '10 minutes')
	`, aliceID, httpx.SHA256Hex("alice@example.com:654321"))
	if err != nil {
		t.Fatalf("seed second OTP: %v", err)
	}
	rec = env.doJSON(http.MethodPost, "/api/v1/auth/otp/verify", map[string]any{
		"email": "alice@example.com",
		"code":  "654321",
	}, "", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("inactive user OTP verify expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestIntegrationOrgsTeamsInvitationsProjectsAndIDOR(t *testing.T) {
	env := newIntegrationEnv(t)

	aliceID, aliceToken, _ := env.registerUser("alice@example.com", "Password123!", "Alice Owner")
	bobID, bobToken, _ := env.registerUser("bob@example.com", "Password123!", "Bob Admin")
	_, charlieToken, _ := env.registerUser("charlie@example.com", "Password123!", "Charlie Outsider")

	// Alice creates Org A
	rec := env.doJSON(http.MethodPost, "/api/v1/organizations", map[string]any{
		"name":        "Org Alpha",
		"description": "Primary workspace",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create Org Alpha expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	orgAID := int64(decodeMap(t, rec)["id"].(float64))

	// Charlie creates Org B and a Team inside Org B
	rec = env.doJSON(http.MethodPost, "/api/v1/organizations", map[string]any{"name": "Org Beta"}, charlieToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create Org Beta expected 201, got %d", rec.Code)
	}
	orgBID := int64(decodeMap(t, rec)["id"].(float64))

	rec = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/organizations/%d/teams", orgBID), map[string]any{
		"name": "Beta Core Team",
	}, charlieToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create Beta team expected 201, got %d", rec.Code)
	}
	betaTeamID := int64(decodeMap(t, rec)["id"].(float64))

	// Regression: Alice (owner of Org A) CANNOT add a member to Org B's team (cross-tenant IDOR -> 404)
	rec = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/organizations/%d/teams/%d/members", orgAID, betaTeamID), map[string]any{
		"user_id": aliceID,
		"role":    "member",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant team member add expected 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// Alice invites Bob as admin to Org A
	rec = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/invitations/organizations/%d/invitations", orgAID), map[string]any{
		"email": "bob@example.com",
		"role":  "admin",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("invite Bob expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	invToken := decodeMap(t, rec)["token"].(string)

	// Bob accepts invitation
	rec = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/invitations/invitations/%s/accept", invToken), map[string]any{}, bobToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("accept invite expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify subscription current_users_count was updated to 2
	rec = env.doJSON(http.MethodGet, fmt.Sprintf("/api/v1/subscriptions/organizations/%d/usage", orgAID), nil, aliceToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get usage expected 200, got %d", rec.Code)
	}
	usage := decodeMap(t, rec)
	if int(usage["current_users"].(float64)) != 2 {
		t.Fatalf("expected current_users=2 after invite accept, got %+v", usage)
	}

	// Regression: Bob (org admin) CANNOT promote himself to owner or demote Alice (owner)
	rec = env.doJSON(http.MethodPost, "/api/v1/auth/organization/update-member-role", map[string]any{
		"organizationId": orgAID,
		"memberId":       bobID,
		"role":           "owner",
	}, bobToken, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org admin self-promotion to owner expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = env.doJSON(http.MethodPost, "/api/v1/auth/organization/update-member-role", map[string]any{
		"organizationId": orgAID,
		"memberId":       aliceID,
		"role":           "member",
	}, bobToken, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("org admin demoting owner expected 403, got %d: %s", rec.Code, rec.Body.String())
	}

	// Projects CRUD + cross-member visibility + CSV export
	rec = env.doJSON(http.MethodPost, "/api/v1/projects", map[string]any{
		"organization_id": orgAID,
		"name":            "Alpha Launch",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	projID := int64(decodeMap(t, rec)["id"].(float64))

	rec = env.doJSON(http.MethodGet, fmt.Sprintf("/api/v1/projects?organization_id=%d", orgAID), nil, bobToken, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alpha Launch") {
		t.Fatalf("Bob listing org projects failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = env.doJSON(http.MethodPut, fmt.Sprintf("/api/v1/projects/%d", projID), map[string]any{
		"name":   "Alpha Launch v2",
		"status": "completed",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update project expected 200, got %d", rec.Code)
	}

	rec = env.doJSON(http.MethodGet, "/api/v1/projects/export/csv", nil, aliceToken, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Alpha Launch v2") {
		t.Fatalf("CSV export failed: %d", rec.Code)
	}

	// Alice removes Bob from Org A -> current_users_count drops back to 1
	rec = env.doJSON(http.MethodDelete, fmt.Sprintf("/api/v1/organizations/%d/members/%d", orgAID, bobID), nil, aliceToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove Bob expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = env.doJSON(http.MethodGet, fmt.Sprintf("/api/v1/subscriptions/organizations/%d/usage", orgAID), nil, aliceToken, nil, nil)
	usage = decodeMap(t, rec)
	if int(usage["current_users"].(float64)) != 1 {
		t.Fatalf("expected current_users=1 after member removal, got %+v", usage)
	}
}

func TestIntegrationSubscriptionsFiscalAdminAndMCP(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := t.Context()

	aliceID, aliceToken, _ := env.registerUser("alice@example.com", "Password123!", "Alice")
	_, superToken, _ := env.registerUser("super@example.com", "Password123!", "Super Admin")

	// Promote second user to platform superuser
	if _, err := env.pool.Exec(ctx, `UPDATE users SET role = 'admin', is_superuser = TRUE WHERE email = 'super@example.com'`); err != nil {
		t.Fatalf("promote superuser: %v", err)
	}

	// Alice creates an organization
	rec := env.doJSON(http.MethodPost, "/api/v1/organizations", map[string]any{"name": "Billing Corp"}, aliceToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org expected 201, got %d", rec.Code)
	}
	orgID := int64(decodeMap(t, rec)["id"].(float64))

	// Public plans catalog has seeded plans
	rec = env.doJSON(http.MethodGet, "/api/v1/subscriptions/plans", nil, "", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "starter") {
		t.Fatalf("GET /api/v1/subscriptions/plans failed: %d %s", rec.Code, rec.Body.String())
	}

	// Regression: checkout must reject mismatched explicit price_id for a higher-tier plan
	env.cfg.StripeSecretKey = "sk_test_dummy"
	if _, err := env.pool.Exec(ctx, `UPDATE subscription_plans SET stripe_price_id_monthly = 'price_starter_m' WHERE name = 'starter'`); err != nil {
		t.Fatalf("set starter price: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE subscription_plans SET stripe_price_id_monthly = 'price_business_m' WHERE name = 'business'`); err != nil {
		t.Fatalf("set business price: %v", err)
	}
	rec = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/subscriptions/organizations/%d/checkout", orgID), map[string]any{
		"plan":     "business",
		"cycle":    "monthly",
		"price_id": "price_starter_m",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched plan/price_id checkout expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	env.cfg.StripeSecretKey = ""

	// Fiscal tax info CRUD + signed webhook update
	rec = env.doJSON(http.MethodPost, "/api/v1/fiscal/tax-info", map[string]any{
		"cpf_cnpj":             "52998224725",
		"full_name":            "Alice Test",
		"email":                "alice@example.com",
		"address_street":       "Av Paulista",
		"address_number":       "1000",
		"address_neighborhood": "Bela Vista",
		"address_city":         "Sao Paulo",
		"address_state":        "SP",
		"address_postal_code":  "01310-100",
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("upsert tax-info expected 200/201, got %d: %s", rec.Code, rec.Body.String())
	}

	// Seed an NFS-e invoice and update it via HMAC-signed fiscal webhook
	_, err := env.pool.Exec(ctx, `
		INSERT INTO fiscal_nfse_invoices (user_id, external_id, status, amount_cents, description)
		VALUES ($1, 'nfse_ext_1', 'pending', 2990, 'Pro Plan')
	`, aliceID)
	if err != nil {
		t.Fatalf("seed nfse: %v", err)
	}
	whBody := []byte(`{"id":"nfse_ext_1","status":"authorized","pdf_url":"https://nfse.example.com/1.pdf"}`)
	mac := hmac.New(sha256.New, []byte(env.cfg.FiscalWebhookSecret))
	mac.Write(whBody)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	whReq := httptest.NewRequest(http.MethodPost, "/api/v1/fiscal/webhook", bytes.NewReader(whBody))
	whReq.Header.Set("Content-Type", "application/json")
	whReq.Header.Set("X-Webhook-Signature", sig)
	whRec := httptest.NewRecorder()
	env.router.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK {
		t.Fatalf("signed fiscal webhook expected 200, got %d: %s", whRec.Code, whRec.Body.String())
	}

	var updatedStatus string
	if err := env.pool.QueryRow(ctx, `SELECT status FROM fiscal_nfse_invoices WHERE external_id = 'nfse_ext_1'`).Scan(&updatedStatus); err != nil || updatedStatus != "authorized" {
		t.Fatalf("expected nfse status=authorized, got %q (err=%v)", updatedStatus, err)
	}

	// Admin endpoints: regular user gets 403, superuser gets 200
	rec = env.doJSON(http.MethodGet, "/api/v1/admin/stats", nil, aliceToken, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin /admin/stats expected 403, got %d", rec.Code)
	}
	rec = env.doJSON(http.MethodGet, "/api/v1/admin/stats", nil, superToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("superuser /admin/stats expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Superuser (non-member) can invite into Alice's org via fixed canManageOrgUser
	rec = env.doJSON(http.MethodPost, fmt.Sprintf("/api/v1/invitations/organizations/%d/invitations", orgID), map[string]any{
		"email": "invited-by-super@example.com",
		"role":  "member",
	}, superToken, nil, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("superuser org invite expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	// Authenticated MCP tools/call lists Alice's organization
	rec = env.doJSON(http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_my_organizations", "arguments": map[string]any{}},
	}, aliceToken, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Billing Corp") {
		t.Fatalf("MCP list_my_organizations failed: %d %s", rec.Code, rec.Body.String())
	}
}
