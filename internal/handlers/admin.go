package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

// MountAdminRoutes attaches /api/v1/admin/* endpoints (FastAPI parity).
func (d *Deps) MountAdminRoutes(r chi.Router) {
	r.Group(func(admin chi.Router) {
		admin.Use(d.Auth.RequireAdmin)
		admin.Route("/admin", func(ar chi.Router) {
			ar.Get("/users", d.handleAdminListUsers)
			ar.Get("/users/{userId}", d.handleAdminGetUser)
			ar.Patch("/users/{userId}", d.handleAdminUpdateUser)
			ar.Delete("/users/{userId}", d.handleAdminDeleteUser)
			ar.Post("/users/invite", d.handleAdminInviteUser)
			ar.Get("/stats", d.handleAdminStats)
			ar.Get("/analytics/overview", d.handleAdminAnalyticsOverview)
			ar.Get("/analytics/users-growth", d.handleAdminUsersGrowth)
			ar.Get("/analytics/revenue-chart", d.handleAdminRevenueChart)
			ar.Get("/activity-logs", d.handleAdminActivityLogs)
		})
	})
}

func (d *Deps) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	page := httpx.QueryInt(r, "page", 1, 1, 1000)
	size := httpx.QueryInt(r, "size", 20, 1, 100)
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	role := strings.TrimSpace(r.URL.Query().Get("role"))

	where := []string{"1=1"}
	args := []any{}
	argIdx := 1
	if search != "" {
		where = append(where, fmt.Sprintf("(name ILIKE $%d OR email ILIKE $%d)", argIdx, argIdx))
		args = append(args, "%"+search+"%")
		argIdx++
	}
	if role != "" {
		where = append(where, fmt.Sprintf("role = $%d", argIdx))
		args = append(args, role)
		argIdx++
	}
	whereClause := strings.Join(where, " AND ")

	var total int
	_ = d.Pool.QueryRow(r.Context(), "SELECT COUNT(*) FROM users WHERE "+whereClause, args...).Scan(&total)

	queryArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := d.Pool.Query(r.Context(),
		fmt.Sprintf("SELECT %s FROM users WHERE %s ORDER BY created_at DESC LIMIT $%d OFFSET $%d", userSelectCols, whereClause, argIdx, argIdx+1),
		queryArgs...,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to query users")
		return
	}
	defer rows.Close()

	items := []*models.User{}
	for rows.Next() {
		if u, err := scanUser(rows); err == nil {
			items = append(items, u)
		}
	}
	pages := (total + size - 1) / size
	if pages == 0 {
		pages = 1
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
		"page":  page,
		"size":  size,
		"pages": pages,
	})
}

func (d *Deps) handleAdminGetUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "userId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}
	u, err := LoadUserByID(d.Pool)(r.Context(), id)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "User not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, u)
}

func (d *Deps) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "userId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}
	var body struct {
		Name       *string `json:"name"`
		Role       *string `json:"role"`
		Status     *string `json:"status"`
		IsActive   *bool   `json:"is_active"`
		IsVerified *bool   `json:"is_verified"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	updated, err := scanUser(d.Pool.QueryRow(r.Context(), `
		UPDATE users SET
			name = COALESCE($1, name),
			role = COALESCE($2, role),
			status = COALESCE($3, status),
			is_active = COALESCE($4, is_active),
			is_verified = COALESCE($5, is_verified),
			updated_at = NOW()
		WHERE id = $6
		RETURNING `+userSelectCols, body.Name, body.Role, body.Status, body.IsActive, body.IsVerified, id))
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "User not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (d *Deps) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	admin := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "userId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}
	if id == admin.ID {
		httpx.WriteError(w, http.StatusBadRequest, "Cannot delete your own admin account")
		return
	}
	tag, err := d.Pool.Exec(r.Context(), `DELETE FROM users WHERE id = $1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		httpx.WriteError(w, http.StatusNotFound, "User not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "User deleted"})
}

func (d *Deps) handleAdminInviteUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
		Name  string `json:"name"`
		Role  string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" || !strings.Contains(email, "@") {
		httpx.WriteError(w, http.StatusBadRequest, "Valid email required")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = strings.Split(email, "@")[0]
	}
	if body.Role == "" {
		body.Role = "user"
	}
	user, err := scanUser(d.Pool.QueryRow(r.Context(), `
		INSERT INTO users (email, name, role, status, is_active, is_verified)
		VALUES ($1, $2, $3, 'invited', TRUE, FALSE)
		RETURNING `+userSelectCols, email, name, body.Role))
	if err != nil {
		httpx.WriteError(w, http.StatusConflict, "User with this email already exists")
		return
	}
	if token, err := d.createVerificationToken(r.Context(), &user.ID, user.Email, "reset_password", 48*time.Hour); err == nil {
		_ = d.Email.SendPasswordReset(r.Context(), user.Email, token)
	}
	httpx.WriteJSON(w, http.StatusCreated, user)
}

func (d *Deps) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	var total, verified, active, admins, members int
	_ = d.Pool.QueryRow(r.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE is_verified),
			COUNT(*) FILTER (WHERE is_active),
			COUNT(*) FILTER (WHERE role = 'admin' OR is_superuser),
			COUNT(*) FILTER (WHERE role != 'admin' AND NOT is_superuser)
		FROM users
	`).Scan(&total, &verified, &active, &admins, &members)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"total_users":    total,
		"verified_users": verified,
		"active_users":   active,
		"admin_users":    admins,
		"member_users":   members,
	})
}

func (d *Deps) handleAdminAnalyticsOverview(w http.ResponseWriter, r *http.Request) {
	var totalUsers, new30, new7, totalOrgs, activeSubs int
	var totalRev, rev30 int64
	_ = d.Pool.QueryRow(r.Context(), `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE created_at >= NOW() - INTERVAL '30 days'),
			COUNT(*) FILTER (WHERE created_at >= NOW() - INTERVAL '7 days')
		FROM users
	`).Scan(&totalUsers, &new30, &new7)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM organizations`).Scan(&totalOrgs)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM organization_subscriptions WHERE status IN ('active','trialing')`).Scan(&activeSubs)
	_ = d.Pool.QueryRow(r.Context(), `
		SELECT
			COALESCE(SUM(amount) FILTER (WHERE status = 'paid'), 0),
			COALESCE(SUM(amount) FILTER (WHERE status = 'paid' AND invoice_date >= NOW() - INTERVAL '30 days'), 0)
		FROM billing_history
	`).Scan(&totalRev, &rev30)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"users": map[string]any{
			"total":            totalUsers,
			"new_last_30_days": new30,
			"new_last_7_days":  new7,
		},
		"organizations": map[string]any{"total": totalOrgs},
		"subscriptions": map[string]any{"active": activeSubs},
		"revenue": map[string]any{
			"total":        totalRev,
			"last_30_days": rev30,
			"currency":     "USD",
		},
	})
}

func (d *Deps) handleAdminUsersGrowth(w http.ResponseWriter, r *http.Request) {
	days := httpx.QueryInt(r, "days", 30, 1, 365)
	rows, err := d.Pool.Query(r.Context(), `
		SELECT TO_CHAR(DATE_TRUNC('day', created_at), 'YYYY-MM-DD') AS day, COUNT(*)
		FROM users
		WHERE created_at >= NOW() - ($1 || ' days')::interval
		GROUP BY 1 ORDER BY 1 ASC
	`, days)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to query user growth")
		return
	}
	defer rows.Close()
	points := []map[string]any{}
	for rows.Next() {
		var day string
		var cnt int
		if rows.Scan(&day, &cnt) == nil {
			points = append(points, map[string]any{"date": day, "value": cnt})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": points})
}

func (d *Deps) handleAdminRevenueChart(w http.ResponseWriter, r *http.Request) {
	days := httpx.QueryInt(r, "days", 30, 1, 365)
	rows, err := d.Pool.Query(r.Context(), `
		SELECT TO_CHAR(DATE_TRUNC('day', invoice_date), 'YYYY-MM-DD') AS day, COALESCE(SUM(amount), 0)
		FROM billing_history
		WHERE status = 'paid' AND invoice_date >= NOW() - ($1 || ' days')::interval
		GROUP BY 1 ORDER BY 1 ASC
	`, days)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to query revenue chart")
		return
	}
	defer rows.Close()
	points := []map[string]any{}
	for rows.Next() {
		var day string
		var amount int64
		if rows.Scan(&day, &amount) == nil {
			points = append(points, map[string]any{"date": day, "value": amount})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": points, "currency": "USD"})
}

func (d *Deps) handleAdminActivityLogs(w http.ResponseWriter, r *http.Request) {
	page := httpx.QueryInt(r, "page", 1, 1, 1000)
	size := httpx.QueryInt(r, "size", 25, 1, 100)
	actionType := strings.TrimSpace(r.URL.Query().Get("action_type"))

	where := []string{"1=1"}
	args := []any{}
	argIdx := 1
	if actionType != "" {
		where = append(where, fmt.Sprintf("action_type = $%d", argIdx))
		args = append(args, actionType)
		argIdx++
	}
	if uid, err := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64); err == nil && uid > 0 {
		where = append(where, fmt.Sprintf("user_id = $%d", argIdx))
		args = append(args, uid)
		argIdx++
	}
	if oid, err := strconv.ParseInt(r.URL.Query().Get("organization_id"), 10, 64); err == nil && oid > 0 {
		where = append(where, fmt.Sprintf("organization_id = $%d", argIdx))
		args = append(args, oid)
		argIdx++
	}
	whereClause := strings.Join(where, " AND ")

	var total int
	_ = d.Pool.QueryRow(r.Context(), "SELECT COUNT(*) FROM activity_logs WHERE "+whereClause, args...).Scan(&total)

	queryArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := d.Pool.Query(r.Context(),
		fmt.Sprintf(`
			SELECT id, user_id, organization_id, action_type, resource_type, resource_id, description, ip_address, user_agent, metadata, created_at
			FROM activity_logs WHERE %s ORDER BY created_at DESC LIMIT $%d OFFSET $%d
		`, whereClause, argIdx, argIdx+1),
		queryArgs...,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to query activity logs")
		return
	}
	defer rows.Close()
	items := []models.ActivityLog{}
	for rows.Next() {
		var l models.ActivityLog
		if rows.Scan(&l.ID, &l.UserID, &l.OrganizationID, &l.ActionType, &l.ResourceType, &l.ResourceID, &l.Description, &l.IPAddress, &l.UserAgent, &l.Metadata, &l.CreatedAt) == nil {
			items = append(items, l)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": total,
		"page":  page,
		"size":  size,
	})
}
