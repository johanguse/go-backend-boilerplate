package server

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/johanguse/go-backend-boilerplate/internal/config"
	"github.com/johanguse/go-backend-boilerplate/internal/handlers"
	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
)

// New builds the complete Chi + Huma v2 HTTP router with all middleware and domain routes.
func New(cfg *config.Config, deps *handlers.Deps) chi.Router {
	r := chi.NewRouter()

	// Core stdlib-compatible middleware stack
	r.Use(chimw.RequestID)
	r.Use(chimw.Recoverer)
	r.Use(chimw.Timeout(60 * time.Second))
	r.Use(slogRequestLogger)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   cfg.AllowedOrigin,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-Captcha-Response", "X-CSRF-Token", "Stripe-Signature"},
		ExposedHeaders:   []string{"Link"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	r.Use(middleware.CSRFOrigin(cfg.AllowedOrigin, cfg.SessionCookieName))

	// Huma v2 OpenAPI 3.1 + Scalar Docs (/openapi.json & /docs)
	humaCfg := huma.DefaultConfig("Go SaaS Boilerplate API", "1.0.0")
	humaCfg.DocsPath = "/docs"
	humaCfg.OpenAPIPath = "/openapi"
	if cfg.IsProduction() {
		humaCfg.DocsPath = ""
		humaCfg.OpenAPIPath = ""
	}
	api := humachi.New(r, humaCfg)
	deps.RegisterHealthAndConfig(api)

	// Read-only Model Context Protocol (MCP) server at POST /mcp
	deps.MountMCPRoutes(r)

	// API v1 domain routes
	r.Route("/api/v1", func(v1 chi.Router) {
		v1.Route("/auth", deps.MountAuthRoutes)
		deps.MountUserRoutes(v1)
		deps.MountOrganizationRoutes(v1)
		deps.MountInvitationRoutes(v1)
		deps.MountProjectRoutes(v1)
		deps.MountAdminRoutes(v1)
		deps.MountSubscriptionRoutes(v1)
		deps.MountUploadRoutes(v1)
		deps.MountAIRoutes(v1)
		deps.MountFiscalRoutes(v1)
	})

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{
			"detail": "Not Found",
			"path":   r.URL.Path,
		})
	})

	return r
}

func slogRequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		slog.Info("http.request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", ww.Status(),
			"bytes", ww.BytesWritten(),
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", chimw.GetReqID(r.Context()),
		)
	})
}
