package services

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ActivityService records auditable user and organization actions.
type ActivityService struct {
	Pool *pgxpool.Pool
}

// Log writes an activity log entry best-effort without breaking the caller request.
func (a *ActivityService) Log(ctx context.Context, userID, orgID *int64, action, resourceType, resourceID, desc string, r *http.Request, meta map[string]any) {
	if a == nil || a.Pool == nil {
		return
	}
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, _ := json.Marshal(meta)
	var ip, ua *string
	if r != nil {
		addr := r.RemoteAddr
		agent := r.UserAgent()
		ip = &addr
		ua = &agent
	}
	_, err := a.Pool.Exec(ctx, `
		INSERT INTO activity_logs (user_id, organization_id, action_type, resource_type, resource_id, description, ip_address, user_agent, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, userID, orgID, action, nullStr(resourceType), nullStr(resourceID), nullStr(desc), ip, ua, metaJSON)
	if err != nil {
		slog.Warn("activity_log.insert_failed", "action", action, "err", err)
	}
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
