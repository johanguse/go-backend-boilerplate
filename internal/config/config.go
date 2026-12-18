package config

import (
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Config holds all runtime configuration loaded from environment variables.
type Config struct {
	Environment   string
	Port          int
	FrontendURL   string
	AllowedOrigin []string

	DatabaseURL string
	AutoMigrate bool

	JWTSecret          string
	JWTLifetimeSeconds int
	RefreshTokenDays   int
	SessionCookieName  string

	TurnstileSiteKey   string
	TurnstileSecretKey string

	GoogleClientID     string
	GoogleClientSecret string
	GitHubClientID     string
	GitHubClientSecret string

	// Cloudflare Email Service over SMTP. Empty SMTPPassword = log emails only.
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	SMTPPassword  string
	EmailFrom     string
	EmailFromName string

	StripeSecretKey     string
	StripeWebhookSecret string
	StripePublicKey     string

	R2EndpointURL     string
	R2AccessKeyID     string
	R2SecretAccessKey string
	R2BucketName      string
	R2PublicURL       string

	AIAPIKey    string
	AIBaseURL   string
	AIModel     string
	AIMaxTokens int

	FiscalEnabled       bool
	FiscalAPIKey        string
	FiscalAPIBaseURL    string
	FiscalWebhookSecret string

	MCPEnabled bool
}

// Load reads optional .env files and environment variables into Config.
func Load() *Config {
	_ = godotenv.Load()

	frontendURL := strings.TrimRight(getEnv("FRONTEND_URL", "http://localhost:5173"), "/")
	originsRaw := getEnv("ALLOWED_ORIGINS", frontendURL+",http://localhost:3000")
	var origins []string
	seen := map[string]struct{}{}
	for _, raw := range strings.Split(originsRaw, ",") {
		o := strings.TrimRight(strings.TrimSpace(raw), "/")
		if o != "" {
			if _, ok := seen[o]; !ok {
				seen[o] = struct{}{}
				origins = append(origins, o)
			}
		}
	}
	if frontendURL != "" {
		if _, ok := seen[frontendURL]; !ok {
			origins = append(origins, frontendURL)
		}
	}

	return &Config{
		Environment:         getEnv("ENVIRONMENT", "development"),
		Port:                getEnvInt("PORT", 8000),
		FrontendURL:         frontendURL,
		AllowedOrigin:       origins,
		DatabaseURL:         getEnv("DATABASE_URL", "postgresql://postgres:postgres@localhost:5432/app?sslmode=disable"),
		AutoMigrate:         getEnvBool("AUTO_MIGRATE", true),
		JWTSecret:           getEnv("JWT_SECRET", "dev-insecure-jwt-secret-change-in-production-32chars"),
		JWTLifetimeSeconds:  getEnvInt("JWT_LIFETIME_SECONDS", 3600),
		RefreshTokenDays:    getEnvInt("REFRESH_TOKEN_DAYS", 30),
		SessionCookieName:   getEnv("SESSION_COOKIE_NAME", "better-auth.session_token"),
		TurnstileSiteKey:    strings.TrimSpace(os.Getenv("TURNSTILE_SITE_KEY")),
		TurnstileSecretKey:  strings.TrimSpace(os.Getenv("TURNSTILE_SECRET_KEY")),
		GoogleClientID:      strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		GoogleClientSecret:  strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")),
		GitHubClientID:      strings.TrimSpace(os.Getenv("GITHUB_CLIENT_ID")),
		GitHubClientSecret:  strings.TrimSpace(os.Getenv("GITHUB_CLIENT_SECRET")),
		SMTPHost:            getEnv("SMTP_HOST", "smtp.mx.cloudflare.net"),
		SMTPPort:            getEnvInt("SMTP_PORT", 465),
		SMTPUsername:        getEnv("SMTP_USERNAME", "api_token"),
		SMTPPassword:        strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
		EmailFrom:           getEnv("EMAIL_FROM", "noreply@example.com"),
		EmailFromName:       strings.TrimSpace(os.Getenv("EMAIL_FROM_NAME")),
		StripeSecretKey:     strings.TrimSpace(os.Getenv("STRIPE_SECRET_KEY")),
		StripeWebhookSecret: strings.TrimSpace(os.Getenv("STRIPE_WEBHOOK_SECRET")),
		StripePublicKey:     strings.TrimSpace(os.Getenv("STRIPE_PUBLIC_KEY")),
		R2EndpointURL:       strings.TrimSpace(os.Getenv("R2_ENDPOINT_URL")),
		R2AccessKeyID:       strings.TrimSpace(os.Getenv("R2_ACCESS_KEY_ID")),
		R2SecretAccessKey:   strings.TrimSpace(os.Getenv("R2_SECRET_ACCESS_KEY")),
		R2BucketName:        strings.TrimSpace(os.Getenv("R2_BUCKET_NAME")),
		R2PublicURL:         strings.TrimRight(strings.TrimSpace(os.Getenv("R2_PUBLIC_URL")), "/"),
		AIAPIKey:            strings.TrimSpace(os.Getenv("AI_API_KEY")),
		AIBaseURL:           getEnv("AI_BASE_URL", "https://openrouter.ai/api/v1"),
		AIModel:             getEnv("AI_MODEL", "openai/gpt-4o-mini"),
		AIMaxTokens:         getEnvInt("AI_MAX_TOKENS", 2048),
		FiscalEnabled:       getEnvBool("FISCAL_ENABLED", false),
		FiscalAPIKey:        strings.TrimSpace(os.Getenv("FISCAL_API_KEY")),
		FiscalAPIBaseURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("FISCAL_API_BASE_URL")), "/"),
		FiscalWebhookSecret: strings.TrimSpace(os.Getenv("FISCAL_WEBHOOK_SECRET")),
		MCPEnabled:          getEnvBool("MCP_ENABLED", true),
	}
}

// IsProduction reports whether the server is running in production mode.
func (c *Config) IsProduction() bool {
	return strings.EqualFold(c.Environment, "production")
}

// OAuthProviders returns the enabled social OAuth provider identifiers.
func (c *Config) OAuthProviders() []string {
	providers := []string{}
	if c.GoogleClientID != "" && c.GoogleClientSecret != "" {
		providers = append(providers, "google")
	}
	if c.GitHubClientID != "" && c.GitHubClientSecret != "" {
		providers = append(providers, "github")
	}
	return providers
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}
