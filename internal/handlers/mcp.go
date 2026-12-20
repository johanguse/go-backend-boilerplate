package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
)

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *mcpError `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

var mcpTools = []mcpToolDef{
	{
		Name:        "health_status",
		Description: "Check API and PostgreSQL database connectivity status.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "list_subscription_plans",
		Description: "List active SaaS subscription plans and limits.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "list_my_organizations",
		Description: "List organizations the authenticated Bearer/cookie user belongs to.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		Name:        "list_my_projects",
		Description: "List projects accessible to the authenticated user.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"organization_id": map[string]any{"type": "integer", "description": "Optional organization ID filter"},
			},
		},
	},
}

// MountMCPRoutes exposes a read-only Model Context Protocol (MCP) JSON-RPC 2.0 endpoint at /mcp.
func (d *Deps) MountMCPRoutes(r chi.Router) {
	if !d.Cfg.MCPEnabled {
		return
	}
	r.With(d.Auth.Optional).Post("/mcp", d.handleMCP)
}

func (d *Deps) handleMCP(w http.ResponseWriter, r *http.Request) {
	var req mcpRequest
	if err := httpx.DecodeJSON(r, &req); err != nil || req.JSONRPC != "2.0" {
		httpx.WriteJSON(w, http.StatusBadRequest, mcpResponse{
			JSONRPC: "2.0",
			Error:   &mcpError{Code: -32600, Message: "Invalid JSON-RPC 2.0 request"},
		})
		return
	}

	switch req.Method {
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusNoContent)
		return
	case "initialize":
		httpx.WriteJSON(w, http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2025-03-26",
				"serverInfo": map[string]any{
					"name":    "go-backend-boilerplate-mcp",
					"version": "1.0.0",
				},
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
			},
		})
	case "tools/list":
		httpx.WriteJSON(w, http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": mcpTools},
		})
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			httpx.WriteJSON(w, http.StatusOK, mcpResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &mcpError{Code: -32602, Message: "Invalid tool call params"},
			})
			return
		}
		result, rpcErr := d.executeMCPTool(r.Context(), r, params.Name, params.Arguments)
		if rpcErr != nil {
			httpx.WriteJSON(w, http.StatusOK, mcpResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
			return
		}
		text, _ := json.MarshalIndent(result, "", "  ")
		httpx.WriteJSON(w, http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": string(text)},
				},
			},
		})
	default:
		if strings.HasPrefix(req.Method, "notifications/") && req.ID == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &mcpError{Code: -32601, Message: fmt.Sprintf("Method not found: %s", req.Method)},
		})
	}
}

func (d *Deps) executeMCPTool(ctx context.Context, r *http.Request, name string, args map[string]any) (any, *mcpError) {
	switch name {
	case "health_status":
		dbState := "disconnected"
		if d.Pool != nil && d.Pool.Ping(ctx) == nil {
			dbState = "connected"
		}
		return map[string]any{"status": "ok", "database": dbState}, nil

	case "list_subscription_plans":
		if d.Pool == nil {
			return []any{}, nil
		}
		rows, err := d.Pool.Query(ctx, `SELECT name, display_name, price_monthly_usd, price_yearly_usd, max_projects, max_users FROM subscription_plans WHERE is_active = TRUE ORDER BY price_monthly_usd ASC`)
		if err != nil {
			return nil, &mcpError{Code: -32000, Message: "Failed to query plans"}
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var n, dn string
			var pm, py, mp, mu int
			if rows.Scan(&n, &dn, &pm, &py, &mp, &mu) == nil {
				out = append(out, map[string]any{"name": n, "display_name": dn, "price_monthly_usd": pm, "price_yearly_usd": py, "max_projects": mp, "max_users": mu})
			}
		}
		return out, nil

	case "list_my_organizations":
		user := middleware.UserFromContext(ctx)
		if user == nil {
			return nil, &mcpError{Code: -32001, Message: "Authentication required (pass Authorization: Bearer <jwt>)"}
		}
		orgs, err := d.queryUserOrganizations(r, user.ID)
		if err != nil {
			return nil, &mcpError{Code: -32000, Message: "Failed to query organizations"}
		}
		return orgs, nil

	case "list_my_projects":
		user := middleware.UserFromContext(ctx)
		if user == nil {
			return nil, &mcpError{Code: -32001, Message: "Authentication required (pass Authorization: Bearer <jwt>)"}
		}
		var orgFilter int64
		if v, ok := args["organization_id"].(float64); ok {
			orgFilter = int64(v)
		}
		projects, err := d.listUserProjects(r, user.ID, orgFilter)
		if err != nil {
			return nil, &mcpError{Code: -32000, Message: "Failed to query projects"}
		}
		return projects, nil

	default:
		return nil, &mcpError{Code: -32601, Message: fmt.Sprintf("Unknown tool: %s", name)}
	}
}
