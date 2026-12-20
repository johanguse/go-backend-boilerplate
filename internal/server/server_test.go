package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/johanguse/go-backend-boilerplate/internal/config"
	"github.com/johanguse/go-backend-boilerplate/internal/handlers"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/services"
)

func newTestRouter() http.Handler {
	cfg := &config.Config{
		Environment:       "development",
		FrontendURL:       "http://localhost:5173",
		AllowedOrigin:     []string{"http://localhost:5173"},
		JWTSecret:         "test-secret-key-at-least-32-bytes",
		SessionCookieName: "better-auth.session_token",
		FiscalEnabled:     true,
		MCPEnabled:        true,
	}
	deps := &handlers.Deps{
		Cfg: cfg,
		Auth: &middleware.AuthMiddleware{
			JWTSecret:  cfg.JWTSecret,
			CookieName: cfg.SessionCookieName,
			LoadUser:   handlers.LoadUserByID(nil),
		},
		Turnstile: middleware.NewTurnstileVerifier("", ""),
		Email:     services.NewEmailService(services.SMTPConfig{}, "noreply@example.com", "", cfg.FrontendURL),
		AI:        services.NewAIService("", "", "", 1024),
	}
	return New(cfg, deps)
}

func TestCoreEndpointsAndOpenAPI(t *testing.T) {
	router := newTestRouter()

	for _, path := range []string{"/", "/health", "/api/v1/health", "/api/v1/config", "/openapi.json", "/api/v1/auth/turnstile", "/api/v1/auth/social-providers", "/api/v1/fiscal/brazilian-states"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s expected 200, got %d (%s)", path, rec.Code, rec.Body.String())
		}
	}

	// Protected routes reject unauthenticated calls with 401
	for _, path := range []string{"/api/v1/me", "/api/v1/organizations", "/api/v1/projects", "/api/v1/admin/stats"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without auth expected 401, got %d", path, rec.Code)
		}
	}

	// Unknown routes return structured JSON 404
	rec404 := httptest.NewRecorder()
	router.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
	if rec404.Code != http.StatusNotFound {
		t.Errorf("unknown route expected 404, got %d", rec404.Code)
	}
}

func TestMCPEndpoint(t *testing.T) {
	router := newTestRouter()

	callMCP := func(payload map[string]any) map[string]any {
		raw, _ := json.Marshal(payload)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /mcp expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("failed to decode MCP response: %v", err)
		}
		return out
	}

	initRes := callMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if initRes["result"] == nil {
		t.Fatalf("expected initialize result, got %+v", initRes)
	}

	listRes := callMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	resMap, _ := listRes["result"].(map[string]any)
	tools, _ := resMap["tools"].([]any)
	if len(tools) < 4 {
		t.Fatalf("expected at least 4 MCP tools, got %d", len(tools))
	}

	healthRes := callMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "health_status", "arguments": map[string]any{}},
	})
	if healthRes["error"] != nil {
		t.Fatalf("health_status tool failed: %+v", healthRes["error"])
	}

	// Standard MCP client notification after initialize must succeed with 204 No Content
	notifRaw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	notifRec := httptest.NewRecorder()
	notifReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(notifRaw))
	notifReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(notifRec, notifReq)
	if notifRec.Code != http.StatusNoContent {
		t.Fatalf("MCP notifications/initialized expected 204, got %d (%s)", notifRec.Code, notifRec.Body.String())
	}
}
