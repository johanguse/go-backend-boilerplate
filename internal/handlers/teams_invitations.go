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

// MountInvitationRoutes attaches /api/v1/invitations endpoints.
func (d *Deps) MountInvitationRoutes(r chi.Router) {
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)

		authed.Route("/invitations", func(ir chi.Router) {
			ir.Post("/organizations/{organizationId}/invitations", d.handleCreateOrgInvitation)
			ir.Get("/organizations/{organizationId}/invitations", d.handleListOrgInvitations)
			ir.Delete("/organizations/{organizationId}/invitations/{invitationId}", d.handleDeleteOrgInvitation)
			ir.Post("/invitations/{token}/accept", d.handleAcceptInvitationByToken)
			ir.Post("/invitations/{token}/decline", d.handleDeclineInvitationByToken)
			ir.Get("/me", d.handleListUserInvitations)
		})
	})
}

func (d *Deps) handleCreateOrgInvitation(w http.ResponseWriter, r *http.Request) {
	idParam := chi.URLParam(r, "organizationId")
	if idParam == "" {
		idParam = chi.URLParam(r, "id")
	}
	orgID, err := strconv.ParseInt(idParam, 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	var body struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	d.createInvitation(w, r, orgID, body.Email, body.Role)
}

func (d *Deps) handleBetterAuthInviteMember(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrganizationID int64  `json:"organizationId"`
		Email          string `json:"email"`
		Role           string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.OrganizationID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "organizationId and email required")
		return
	}
	d.createInvitation(w, r, body.OrganizationID, body.Email, body.Role)
}

func (d *Deps) createInvitation(w http.ResponseWriter, r *http.Request, orgID int64, rawEmail, role string) {
	user := middleware.UserFromContext(r.Context())
	if _, ok := d.canManageOrgUser(r.Context(), orgID, user); !ok {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	email := strings.ToLower(strings.TrimSpace(rawEmail))
	if email == "" || !strings.Contains(email, "@") {
		httpx.WriteError(w, http.StatusBadRequest, "Valid email is required")
		return
	}
	if role == "" {
		role = "member"
	}
	if role != "admin" && role != "member" {
		httpx.WriteError(w, http.StatusBadRequest, "Role must be 'admin' or 'member'")
		return
	}

	var orgName string
	if err := d.Pool.QueryRow(r.Context(), `SELECT name FROM organizations WHERE id = $1`, orgID).Scan(&orgName); err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Organization not found")
		return
	}

	token, err := httpx.RandomToken(24)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to generate invitation token")
		return
	}
	expiresAt := time.Now().UTC().Add(7 * 24 * time.Hour)

	var inv models.Invitation
	err = d.Pool.QueryRow(r.Context(), `
		INSERT INTO invitations (organization_id, inviter_id, email, role, token, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, 'pending', $6)
		RETURNING id, organization_id, inviter_id, email, role, token, status, expires_at, created_at
	`, orgID, user.ID, email, role, token, expiresAt).Scan(
		&inv.ID, &inv.OrganizationID, &inv.InviterID, &inv.Email, &inv.Role, &inv.Token, &inv.Status, &inv.ExpiresAt, &inv.CreatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to create invitation")
		return
	}
	inv.OrganizationName = orgName
	_ = d.Email.SendInvitation(r.Context(), email, orgName, token)
	d.Activity.Log(r.Context(), &user.ID, &orgID, "invitation.created", "invitation", fmt.Sprintf("%d", inv.ID), "Invited "+email, r, nil)
	httpx.WriteJSON(w, http.StatusCreated, inv)
}

func (d *Deps) handleListOrgInvitations(w http.ResponseWriter, r *http.Request) {
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	d.listInvitationsForOrg(w, r, orgID)
}

func (d *Deps) handleBetterAuthListInvitations(w http.ResponseWriter, r *http.Request) {
	orgID, err := strconv.ParseInt(r.URL.Query().Get("organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "organizationId required")
		return
	}
	d.listInvitationsForOrg(w, r, orgID)
}

func (d *Deps) listInvitationsForOrg(w http.ResponseWriter, r *http.Request, orgID int64) {
	user := middleware.UserFromContext(r.Context())
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT i.id, i.organization_id, o.name, i.inviter_id, i.email, i.role, i.status, i.expires_at, i.created_at
		FROM invitations i
		INNER JOIN organizations o ON o.id = i.organization_id
		WHERE i.organization_id = $1
		ORDER BY i.created_at DESC
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list invitations")
		return
	}
	defer rows.Close()
	list := []models.Invitation{}
	for rows.Next() {
		var inv models.Invitation
		if rows.Scan(&inv.ID, &inv.OrganizationID, &inv.OrganizationName, &inv.InviterID, &inv.Email, &inv.Role, &inv.Status, &inv.ExpiresAt, &inv.CreatedAt) == nil {
			list = append(list, inv)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (d *Deps) handleListUserInvitations(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	rows, err := d.Pool.Query(r.Context(), `
		SELECT i.id, i.organization_id, o.name, i.inviter_id, i.email, i.role, i.token, i.status, i.expires_at, i.created_at
		FROM invitations i
		INNER JOIN organizations o ON o.id = i.organization_id
		WHERE LOWER(i.email) = LOWER($1) AND i.status = 'pending' AND i.expires_at > NOW()
		ORDER BY i.created_at DESC
	`, user.Email)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list user invitations")
		return
	}
	defer rows.Close()
	list := []models.Invitation{}
	for rows.Next() {
		var inv models.Invitation
		if rows.Scan(&inv.ID, &inv.OrganizationID, &inv.OrganizationName, &inv.InviterID, &inv.Email, &inv.Role, &inv.Token, &inv.Status, &inv.ExpiresAt, &inv.CreatedAt) == nil {
			list = append(list, inv)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (d *Deps) handleAcceptInvitationByToken(w http.ResponseWriter, r *http.Request) {
	d.resolveInvitation(w, r, chi.URLParam(r, "token"), 0, true)
}

func (d *Deps) handleDeclineInvitationByToken(w http.ResponseWriter, r *http.Request) {
	d.resolveInvitation(w, r, chi.URLParam(r, "token"), 0, false)
}

func (d *Deps) handleBetterAuthAcceptInvitation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InvitationID int64  `json:"invitationId"`
		Token        string `json:"token"`
	}
	_ = httpx.DecodeJSON(r, &body)
	d.resolveInvitation(w, r, body.Token, body.InvitationID, true)
}

func (d *Deps) handleBetterAuthRejectInvitation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InvitationID int64  `json:"invitationId"`
		Token        string `json:"token"`
	}
	_ = httpx.DecodeJSON(r, &body)
	d.resolveInvitation(w, r, body.Token, body.InvitationID, false)
}

func (d *Deps) resolveInvitation(w http.ResponseWriter, r *http.Request, token string, invID int64, accept bool) {
	user := middleware.UserFromContext(r.Context())
	var inv models.Invitation
	var err error
	if token != "" {
		err = d.Pool.QueryRow(r.Context(), `
			SELECT id, organization_id, email, role, status, expires_at
			FROM invitations WHERE token = $1
		`, token).Scan(&inv.ID, &inv.OrganizationID, &inv.Email, &inv.Role, &inv.Status, &inv.ExpiresAt)
	} else {
		err = d.Pool.QueryRow(r.Context(), `
			SELECT id, organization_id, email, role, status, expires_at
			FROM invitations WHERE id = $1
		`, invID).Scan(&inv.ID, &inv.OrganizationID, &inv.Email, &inv.Role, &inv.Status, &inv.ExpiresAt)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Invitation not found")
		return
	}
	if inv.Status != "pending" || time.Now().UTC().After(inv.ExpiresAt) {
		httpx.WriteError(w, http.StatusBadRequest, "Invitation is no longer valid")
		return
	}
	if !strings.EqualFold(inv.Email, user.Email) {
		httpx.WriteError(w, http.StatusForbidden, "This invitation was issued for a different email address")
		return
	}

	if !accept {
		_, _ = d.Pool.Exec(r.Context(), `UPDATE invitations SET status = 'rejected' WHERE id = $1`, inv.ID)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "status": "rejected"})
		return
	}

	tx, err := d.Pool.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Transaction failed")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	if _, err := tx.Exec(r.Context(), `
		INSERT INTO organization_members (organization_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (organization_id, user_id) DO NOTHING
	`, inv.OrganizationID, user.ID, inv.Role); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to join organization")
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE invitations SET status = 'accepted' WHERE id = $1`, inv.ID); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to accept invitation")
		return
	}
	_, _ = tx.Exec(r.Context(), `
		UPDATE organization_subscriptions SET current_users_count = (
			SELECT COUNT(*) FROM organization_members WHERE organization_id = $1
		), updated_at = NOW() WHERE organization_id = $1
	`, inv.OrganizationID)
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to commit invitation acceptance")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "status": "accepted", "organization_id": inv.OrganizationID})
}

func (d *Deps) handleDeleteOrgInvitation(w http.ResponseWriter, r *http.Request) {
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	invID, err2 := strconv.ParseInt(chi.URLParam(r, "invitationId"), 10, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	d.cancelInvitation(w, r, orgID, invID)
}

func (d *Deps) handleBetterAuthCancelInvitation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrganizationID int64 `json:"organizationId"`
		InvitationID   int64 `json:"invitationId"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.InvitationID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "invitationId required")
		return
	}
	orgID := body.OrganizationID
	if orgID == 0 {
		_ = d.Pool.QueryRow(r.Context(), `SELECT organization_id FROM invitations WHERE id = $1`, body.InvitationID).Scan(&orgID)
	}
	d.cancelInvitation(w, r, orgID, body.InvitationID)
}

func (d *Deps) cancelInvitation(w http.ResponseWriter, r *http.Request, orgID, invID int64) {
	user := middleware.UserFromContext(r.Context())
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `UPDATE invitations SET status = 'canceled' WHERE id = $1 AND organization_id = $2`, invID, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

// --- Teams handlers (nested under /organizations/{id}/teams) ---

func (d *Deps) handleListTeams(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, organization_id, name, slug, description, created_at, updated_at
		FROM teams WHERE organization_id = $1 ORDER BY created_at ASC
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list teams")
		return
	}
	defer rows.Close()
	teams := []models.Team{}
	for rows.Next() {
		var t models.Team
		if rows.Scan(&t.ID, &t.OrganizationID, &t.Name, &t.Slug, &t.Description, &t.CreatedAt, &t.UpdatedAt) == nil {
			teams = append(teams, t)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, teams)
}

func (d *Deps) handleCreateTeam(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	var body struct {
		Name        string  `json:"name"`
		Slug        string  `json:"slug"`
		Description *string `json:"description"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || strings.TrimSpace(body.Name) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "Team name is required")
		return
	}
	slug := slugify(body.Slug)
	if body.Slug == "" {
		slug = slugify(body.Name)
	}
	var t models.Team
	err = d.Pool.QueryRow(r.Context(), `
		INSERT INTO teams (organization_id, name, slug, description)
		VALUES ($1, $2, $3, $4)
		RETURNING id, organization_id, name, slug, description, created_at, updated_at
	`, orgID, strings.TrimSpace(body.Name), slug, body.Description).Scan(
		&t.ID, &t.OrganizationID, &t.Name, &t.Slug, &t.Description, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusConflict, "Team slug already exists in organization")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, t)
}

func (d *Deps) handleGetTeam(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	teamID, err2 := strconv.ParseInt(chi.URLParam(r, "teamId"), 10, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	var t models.Team
	err := d.Pool.QueryRow(r.Context(), `
		SELECT id, organization_id, name, slug, description, created_at, updated_at
		FROM teams WHERE id = $1 AND organization_id = $2
	`, teamID, orgID).Scan(&t.ID, &t.OrganizationID, &t.Name, &t.Slug, &t.Description, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Team not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (d *Deps) handleUpdateTeam(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	teamID, err2 := strconv.ParseInt(chi.URLParam(r, "teamId"), 10, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	var body struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	var t models.Team
	err = d.Pool.QueryRow(r.Context(), `
		UPDATE teams SET name = COALESCE($1, name), description = COALESCE($2, description), updated_at = NOW()
		WHERE id = $3 AND organization_id = $4
		RETURNING id, organization_id, name, slug, description, created_at, updated_at
	`, body.Name, body.Description, teamID, orgID).Scan(&t.ID, &t.OrganizationID, &t.Name, &t.Slug, &t.Description, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Team not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (d *Deps) handleDeleteTeam(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	teamID, err2 := strconv.ParseInt(chi.URLParam(r, "teamId"), 10, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `DELETE FROM teams WHERE id = $1 AND organization_id = $2`, teamID, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleListTeamMembers(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	teamID, err2 := strconv.ParseInt(chi.URLParam(r, "teamId"), 10, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT tm.id, tm.team_id, tm.user_id, tm.role, u.email, u.name, tm.created_at
		FROM team_members tm
		INNER JOIN users u ON u.id = tm.user_id
		INNER JOIN teams t ON t.id = tm.team_id
		WHERE tm.team_id = $1 AND t.organization_id = $2
	`, teamID, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list team members")
		return
	}
	defer rows.Close()
	members := []models.TeamMember{}
	for rows.Next() {
		var m models.TeamMember
		if rows.Scan(&m.ID, &m.TeamID, &m.UserID, &m.Role, &m.Email, &m.Name, &m.CreatedAt) == nil {
			members = append(members, m)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, members)
}

func (d *Deps) handleAddTeamMember(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	teamID, err2 := strconv.ParseInt(chi.URLParam(r, "teamId"), 10, 64)
	if err1 != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	if _, ok := d.canManageOrgUser(r.Context(), orgID, user); !ok {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	var teamExists int
	if err := d.Pool.QueryRow(r.Context(), `SELECT 1 FROM teams WHERE id = $1 AND organization_id = $2`, teamID, orgID).Scan(&teamExists); err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Team not found in this organization")
		return
	}
	var body struct {
		UserID int64  `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.UserID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "user_id required")
		return
	}
	if body.Role == "" {
		body.Role = "member"
	}
	if _, err := d.getOrgMemberRole(r.Context(), orgID, body.UserID); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "User must belong to the organization first")
		return
	}
	if _, err := d.Pool.Exec(r.Context(), `
		INSERT INTO team_members (team_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (team_id, user_id) DO UPDATE SET role = EXCLUDED.role
	`, teamID, body.UserID, body.Role); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to add team member")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"success": true})
}

func (d *Deps) handleRemoveTeamMember(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err1 := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	teamID, err2 := strconv.ParseInt(chi.URLParam(r, "teamId"), 10, 64)
	targetUserID, err3 := strconv.ParseInt(chi.URLParam(r, "userId"), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	if _, ok := d.canManageOrgUser(r.Context(), orgID, user); !ok {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	var teamExists int
	if err := d.Pool.QueryRow(r.Context(), `SELECT 1 FROM teams WHERE id = $1 AND organization_id = $2`, teamID, orgID).Scan(&teamExists); err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Team not found in this organization")
		return
	}
	if _, err := d.Pool.Exec(r.Context(), `DELETE FROM team_members WHERE team_id = $1 AND user_id = $2`, teamID, targetUserID); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to remove team member")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}
