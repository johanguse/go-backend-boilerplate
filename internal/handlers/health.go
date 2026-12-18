package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// RootInfoOutput describes the API root metadata response.
type RootInfoOutput struct {
	Body struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Docs    string `json:"docs"`
		OpenAPI string `json:"openapi"`
		MCP     string `json:"mcp,omitempty"`
	}
}

// HealthOutput describes the health check response payload.
type HealthOutput struct {
	Body struct {
		Status    string `json:"status"`
		Database  string `json:"database"`
		Timestamp string `json:"timestamp"`
	}
}

// PublicConfigOutput describes public feature flags exposed to clients.
type PublicConfigOutput struct {
	Body struct {
		FiscalEnabled bool `json:"fiscal_enabled"`
		MCPEnabled    bool `json:"mcp_enabled"`
	}
}

// RegisterHealthAndConfig registers root, health, and public feature-flag endpoints in Huma OpenAPI.
func (d *Deps) RegisterHealthAndConfig(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-root",
		Method:      http.MethodGet,
		Path:        "/",
		Summary:     "API root metadata",
		Tags:        []string{"Health"},
	}, func(_ context.Context, _ *struct{}) (*RootInfoOutput, error) {
		out := &RootInfoOutput{}
		out.Body.Name = "Go SaaS Boilerplate API"
		out.Body.Version = "1.0.0"
		out.Body.Docs = "/docs"
		out.Body.OpenAPI = "/openapi.json"
		if d.Cfg.MCPEnabled {
			out.Body.MCP = "/mcp"
		}
		return out, nil
	})

	healthHandler := func(ctx context.Context, _ *struct{}) (*HealthOutput, error) {
		out := &HealthOutput{}
		out.Body.Status = "ok"
		out.Body.Database = "disconnected"
		out.Body.Timestamp = time.Now().UTC().Format(time.RFC3339)
		if d.Pool != nil {
			pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if err := d.Pool.Ping(pingCtx); err == nil {
				out.Body.Database = "connected"
			} else {
				out.Body.Status = "degraded"
			}
		}
		return out, nil
	}

	for _, op := range []struct {
		id   string
		path string
	}{
		{"health-root", "/health"},
		{"health-live", "/health/live"},
		{"health-ready", "/health/ready"},
		{"health-ping", "/health/ping"},
		{"health-v1", "/api/v1/health"},
		{"health-v1-live", "/api/v1/health/live"},
		{"health-v1-ready", "/api/v1/health/ready"},
	} {
		huma.Register(api, huma.Operation{
			OperationID: op.id,
			Method:      http.MethodGet,
			Path:        op.path,
			Summary:     "Health check",
			Tags:        []string{"Health"},
		}, healthHandler)
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-public-config",
		Method:      http.MethodGet,
		Path:        "/api/v1/config",
		Summary:     "Public feature flags",
		Tags:        []string{"Config"},
	}, func(_ context.Context, _ *struct{}) (*PublicConfigOutput, error) {
		out := &PublicConfigOutput{}
		out.Body.FiscalEnabled = d.Cfg.FiscalEnabled
		out.Body.MCPEnabled = d.Cfg.MCPEnabled
		return out, nil
	})
}
