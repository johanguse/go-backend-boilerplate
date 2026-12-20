package config

import (
	"reflect"
	"testing"
)

func TestLoadDefaultsAndOverrides(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("PORT", "9090")
	t.Setenv("FRONTEND_URL", "https://app.example.com/")
	t.Setenv("ALLOWED_ORIGINS", "https://app.example.com/, https://admin.example.com/ , https://app.example.com")
	t.Setenv("GOOGLE_CLIENT_ID", "gid")
	t.Setenv("GOOGLE_CLIENT_SECRET", "gsec")
	t.Setenv("GITHUB_CLIENT_ID", "ghid")
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	t.Setenv("FISCAL_ENABLED", "true")
	t.Setenv("MCP_ENABLED", "false")
	t.Setenv("AI_MAX_TOKENS", "not-an-int")

	cfg := Load()
	if !cfg.IsProduction() {
		t.Fatal("expected IsProduction() to be true")
	}
	if cfg.Port != 9090 {
		t.Fatalf("expected port 9090, got %d", cfg.Port)
	}
	if cfg.FrontendURL != "https://app.example.com" {
		t.Fatalf("expected trimmed FrontendURL, got %q", cfg.FrontendURL)
	}
	wantOrigins := []string{"https://app.example.com", "https://admin.example.com"}
	if !reflect.DeepEqual(cfg.AllowedOrigin, wantOrigins) {
		t.Fatalf("AllowedOrigin = %v, want %v", cfg.AllowedOrigin, wantOrigins)
	}
	wantProviders := []string{"google"}
	if !reflect.DeepEqual(cfg.OAuthProviders(), wantProviders) {
		t.Fatalf("OAuthProviders() = %v, want %v", cfg.OAuthProviders(), wantProviders)
	}
	if !cfg.FiscalEnabled {
		t.Fatal("expected FiscalEnabled=true")
	}
	if cfg.MCPEnabled {
		t.Fatal("expected MCPEnabled=false")
	}
	if cfg.AIMaxTokens != 2048 {
		t.Fatalf("expected fallback AIMaxTokens=2048 on invalid int, got %d", cfg.AIMaxTokens)
	}
}

func TestConfigFrontendURLAddedToAllowedOrigins(t *testing.T) {
	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("FRONTEND_URL", "http://localhost:5173/")
	t.Setenv("ALLOWED_ORIGINS", "http://localhost:3000")

	cfg := Load()
	if cfg.IsProduction() {
		t.Fatal("expected IsProduction() to be false")
	}
	want := []string{"http://localhost:3000", "http://localhost:5173"}
	if !reflect.DeepEqual(cfg.AllowedOrigin, want) {
		t.Fatalf("AllowedOrigin = %v, want %v", cfg.AllowedOrigin, want)
	}
}
