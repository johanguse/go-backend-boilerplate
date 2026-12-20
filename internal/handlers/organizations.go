package handlers

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

var slugNonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugNonAlnum.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "org"
	}
	return s
}

// MountOrganizationRoutes mounts both /api/v1/organizations and Better Auth /api/v1/auth/organization aliases.
func (d *Deps) MountOrganizationRoutes(r chi.Router) {
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)

		authed.Route("/organizations", func(or chi.Router) {
			or.Get("/", d.handleListOrganizations)
			or.Post("/", d.handleCreateOrganization)
			or.Get("/export/json", d.handleExportOrganizationsJSON)
			or.Get("/export/csv", d.handleExportOrganizationsCSV)
			or.Get("/{id}", d.handleGetOrganization)
			or.Put("/{id}", d.handleUpdateOrganization)
			or.Delete("/{id}", d.handleDeleteOrganization)
			or.Get("/{id}/members", d.handleListOrgMembers)
			or.Delete("/{id}/members/{memberId}", d.handleRemoveOrgMember)
			or.Post("/{id}/invite", d.handleCreateOrgInvitation)
			or.Post("/{id}/logo", d.handleUploadOrgLogo)
			or.Post("/{id}/upload-logo", d.handleUploadOrgLogo)
			or.Delete("/{id}/logo", d.handleDeleteOrgLogo)

			// Teams nested under organization
			or.Get("/{id}/teams", d.handleListTeams)
			or.Post("/{id}/teams", d.handleCreateTeam)
			or.Get("/{id}/teams/{teamId}", d.handleGetTeam)
			or.Put("/{id}/teams/{teamId}", d.handleUpdateTeam)
			or.Delete("/{id}/teams/{teamId}", d.handleDeleteTeam)
			or.Get("/{id}/teams/{teamId}/members", d.handleListTeamMembers)
			or.Post("/{id}/teams/{teamId}/members", d.handleAddTeamMember)
			or.Delete("/{id}/teams/{teamId}/members/{userId}", d.handleRemoveTeamMember)
		})

		// Better Auth compatible aliases used by fastapi-boilerplate-frontend
		authed.Route("/auth/organization", func(ba chi.Router) {
			ba.Get("/", d.handleListOrganizations)
			ba.Get("/list", d.handleListOrganizations)
			ba.Post("/", d.handleCreateOrganization)
			ba.Post("/create", d.handleCreateOrganization)
			ba.Post("/set-active", func(w http.ResponseWriter, _ *http.Request) {
				httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
			})
			ba.Get("/list-members", d.handleBetterAuthListMembers)
			ba.Post("/remove-member", d.handleBetterAuthRemoveMember)
			ba.Post("/update-member-role", d.handleBetterAuthUpdateMemberRole)
			ba.Get("/list-invitations", d.handleBetterAuthListInvitations)
			ba.Get("/list-user-invitations", d.handleListUserInvitations)
			ba.Post("/invite-member", d.handleBetterAuthInviteMember)
			ba.Post("/accept-invitation", d.handleBetterAuthAcceptInvitation)
			ba.Post("/reject-invitation", d.handleBetterAuthRejectInvitation)
			ba.Post("/cancel-invitation", d.handleBetterAuthCancelInvitation)
			ba.Get("/{id}", d.handleGetOrganization)
			ba.Put("/{id}", d.handleUpdateOrganization)
			ba.Delete("/{id}", d.handleDeleteOrganization)
		})
	})
}

func (d *Deps) queryUserOrganizations(r *http.Request, userID int64) ([]models.Organization, error) {
	rows, err := d.Pool.Query(r.Context(), `
		SELECT o.id, o.name, o.slug, o.logo, o.description, o.plan, o.owner_id, om.role, o.created_at, o.updated_at
		FROM organizations o
		INNER JOIN organization_members om ON om.organization_id = o.id
		WHERE om.user_id = $1
		ORDER BY o.created_at ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orgs := []models.Organization{}
	for rows.Next() {
		var o models.Organization
		if err := rows.Scan(&o.ID, &o.Name, &o.Slug, &o.Logo, &o.Description, &o.Plan, &o.OwnerID, &o.MyRole, &o.CreatedAt, &o.UpdatedAt); err != nil {
			continue
		}
		o.Metadata = map[string]any{"role": o.MyRole}
		orgs = append(orgs, o)
	}
	return orgs, nil
}

func (d *Deps) handleListOrganizations(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgs, err := d.queryUserOrganizations(r, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list organizations")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, orgs)
}

func (d *Deps) handleCreateOrganization(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		Name        string  `json:"name"`
		Slug        string  `json:"slug"`
		Description *string `json:"description"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	name := strings.TrimSpace(body.Name)
	if len(name) < 2 {
		httpx.WriteError(w, http.StatusBadRequest, "Organization name must be at least 2 characters")
		return
	}
	slug := slugify(body.Slug)
	if body.Slug == "" {
		slug = slugify(name)
	}

	tx, err := d.Pool.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Transaction failed")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var org models.Organization
	err = tx.QueryRow(r.Context(), `
		INSERT INTO organizations (name, slug, description, plan, owner_id)
		VALUES ($1, $2, $3, 'free', $4)
		RETURNING id, name, slug, logo, description, plan, owner_id, created_at, updated_at
	`, name, slug, body.Description, user.ID).Scan(
		&org.ID, &org.Name, &org.Slug, &org.Logo, &org.Description, &org.Plan, &org.OwnerID, &org.CreatedAt, &org.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			httpx.WriteError(w, http.StatusConflict, "An organization with this slug already exists")
			return
		}
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to create organization")
		return
	}

	if _, err := tx.Exec(r.Context(), `
		INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, 'owner')
	`, org.ID, user.ID); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to add owner membership")
		return
	}

	// Provision default free subscription row if 'free' plan exists
	_, _ = tx.Exec(r.Context(), `
		INSERT INTO organization_subscriptions (organization_id, plan_id, status, billing_cycle, current_users_count)
		SELECT $1, id, 'active', 'monthly', 1 FROM subscription_plans WHERE name = 'free' LIMIT 1
		ON CONFLICT (organization_id) DO NOTHING
	`, org.ID)

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to commit organization")
		return
	}

	org.MyRole = "owner"
	org.Metadata = map[string]any{"role": "owner"}
	d.Activity.Log(r.Context(), &user.ID, &org.ID, "organization.created", "organization", fmt.Sprintf("%d", org.ID), "Organization created", r, nil)
	httpx.WriteJSON(w, http.StatusCreated, org)
}

func (d *Deps) handleGetOrganization(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	var org models.Organization
	err = d.Pool.QueryRow(r.Context(), `
		SELECT id, name, slug, logo, description, plan, owner_id, created_at, updated_at
		FROM organizations WHERE id = $1
	`, orgID).Scan(&org.ID, &org.Name, &org.Slug, &org.Logo, &org.Description, &org.Plan, &org.OwnerID, &org.CreatedAt, &org.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Organization not found")
		return
	}
	org.MyRole = role
	org.Metadata = map[string]any{"role": role}
	httpx.WriteJSON(w, http.StatusOK, org)
}

func (d *Deps) handleUpdateOrganization(w http.ResponseWriter, r *http.Request) {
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
		Name        *string `json:"name"`
		Slug        *string `json:"slug"`
		Logo        *string `json:"logo"`
		Description *string `json:"description"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	var org models.Organization
	err = d.Pool.QueryRow(r.Context(), `
		UPDATE organizations SET
			name = COALESCE($1, name),
			slug = COALESCE($2, slug),
			logo = COALESCE($3, logo),
			description = COALESCE($4, description),
			updated_at = NOW()
		WHERE id = $5
		RETURNING id, name, slug, logo, description, plan, owner_id, created_at, updated_at
	`, body.Name, body.Slug, body.Logo, body.Description, orgID).Scan(
		&org.ID, &org.Name, &org.Slug, &org.Logo, &org.Description, &org.Plan, &org.OwnerID, &org.CreatedAt, &org.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to update organization")
		return
	}
	org.MyRole = role
	org.Metadata = map[string]any{"role": role}
	httpx.WriteJSON(w, http.StatusOK, org)
}

func (d *Deps) handleDeleteOrganization(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if (err != nil || role != "owner") && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Only organization owners can delete an organization")
		return
	}
	_, err = d.Pool.Exec(r.Context(), `DELETE FROM organizations WHERE id = $1`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to delete organization")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleListOrgMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	d.listMembersForOrg(w, r, orgID)
}

func (d *Deps) handleBetterAuthListMembers(w http.ResponseWriter, r *http.Request) {
	orgID, err := strconv.ParseInt(r.URL.Query().Get("organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "organizationId query param required")
		return
	}
	d.listMembersForOrg(w, r, orgID)
}

func (d *Deps) listMembersForOrg(w http.ResponseWriter, r *http.Request, orgID int64) {
	user := middleware.UserFromContext(r.Context())
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT om.id, om.organization_id, om.user_id, om.role, u.email, u.name, u.image, om.created_at
		FROM organization_members om
		INNER JOIN users u ON u.id = om.user_id
		WHERE om.organization_id = $1
		ORDER BY om.created_at ASC
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list members")
		return
	}
	defer rows.Close()
	members := []models.OrganizationMember{}
	for rows.Next() {
		var m models.OrganizationMember
		if rows.Scan(&m.ID, &m.OrganizationID, &m.UserID, &m.Role, &m.Email, &m.Name, &m.Image, &m.CreatedAt) == nil {
			members = append(members, m)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"members": members, "total": len(members)})
}

func (d *Deps) handleRemoveOrgMember(w http.ResponseWriter, r *http.Request) {
	orgID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	memberID, err2 := strconv.ParseInt(chi.URLParam(r, "memberId"), 10, 64)
	if err != nil || err2 != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid ID")
		return
	}
	d.removeOrgMember(w, r, orgID, memberID)
}

func (d *Deps) handleBetterAuthRemoveMember(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrganizationID int64 `json:"organizationId"`
		MemberID       int64 `json:"memberId"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.OrganizationID == 0 || body.MemberID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "organizationId and memberId required")
		return
	}
	d.removeOrgMember(w, r, body.OrganizationID, body.MemberID)
}

func (d *Deps) resolveOrgMember(r *http.Request, orgID, memberOrUserID int64) (int64, string, error) {
	var rowID int64
	var role string
	err := d.Pool.QueryRow(r.Context(), `
		SELECT id, role FROM organization_members WHERE organization_id = $1 AND id = $2
	`, orgID, memberOrUserID).Scan(&rowID, &role)
	if err == nil {
		return rowID, role, nil
	}
	err = d.Pool.QueryRow(r.Context(), `
		SELECT id, role FROM organization_members WHERE organization_id = $1 AND user_id = $2
	`, orgID, memberOrUserID).Scan(&rowID, &role)
	return rowID, role, err
}

func (d *Deps) removeOrgMember(w http.ResponseWriter, r *http.Request, orgID, memberID int64) {
	user := middleware.UserFromContext(r.Context())
	if _, ok := d.canManageOrgUser(r.Context(), orgID, user); !ok {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	targetID, targetRole, err := d.resolveOrgMember(r, orgID, memberID)
	if err != nil || targetRole == "owner" {
		httpx.WriteError(w, http.StatusBadRequest, "Member not found or cannot remove owner")
		return
	}
	tag, err := d.Pool.Exec(r.Context(), `
		DELETE FROM organization_members WHERE id = $1 AND organization_id = $2 AND role != 'owner'
	`, targetID, orgID)
	if err != nil || tag.RowsAffected() == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "Member not found or cannot remove owner")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `
		UPDATE organization_subscriptions SET current_users_count = (
			SELECT COUNT(*) FROM organization_members WHERE organization_id = $1
		), updated_at = NOW() WHERE organization_id = $1
	`, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleBetterAuthUpdateMemberRole(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		OrganizationID int64  `json:"organizationId"`
		MemberID       int64  `json:"memberId"`
		Role           string `json:"role"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.OrganizationID == 0 || body.MemberID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "organizationId, memberId, and role required")
		return
	}
	if body.Role != "admin" && body.Role != "member" && body.Role != "owner" {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid role")
		return
	}
	callerRole, ok := d.canManageOrgUser(r.Context(), body.OrganizationID, user)
	if !ok {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	isPlatformAdmin := user.IsSuperuser || user.Role == "admin"
	if body.Role == "owner" && callerRole != "owner" && !isPlatformAdmin {
		httpx.WriteError(w, http.StatusForbidden, "Only the organization owner can assign the owner role")
		return
	}
	targetID, targetRole, err := d.resolveOrgMember(r, body.OrganizationID, body.MemberID)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Member not found")
		return
	}
	if targetRole == "owner" && callerRole != "owner" && !isPlatformAdmin {
		httpx.WriteError(w, http.StatusForbidden, "Cannot modify the organization owner's role")
		return
	}
	_, err = d.Pool.Exec(r.Context(), `
		UPDATE organization_members SET role = $1 WHERE id = $2 AND organization_id = $3
	`, body.Role, targetID, body.OrganizationID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to update role")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "role": body.Role})
}

func (d *Deps) handleUploadOrgLogo(w http.ResponseWriter, r *http.Request) {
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
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage is not configured")
		return
	}
	if err := r.ParseMultipartForm(5 << 20); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Multipart form error")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Missing 'file' field")
		return
	}
	defer func() { _ = file.Close() }()
	key, url, err := d.Storage.Upload(r.Context(), fmt.Sprintf("logos/org-%d", orgID), header.Filename, header.Header.Get("Content-Type"), file)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to upload logo")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `UPDATE organizations SET logo = $1, updated_at = NOW() WHERE id = $2`, url, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "logo": url})
}

func (d *Deps) handleDeleteOrgLogo(w http.ResponseWriter, r *http.Request) {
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
	_, _ = d.Pool.Exec(r.Context(), `UPDATE organizations SET logo = NULL, updated_at = NOW() WHERE id = $1`, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleExportOrganizationsJSON(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgs, err := d.queryUserOrganizations(r, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to export organizations")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="organizations.json"`)
	httpx.WriteJSON(w, http.StatusOK, orgs)
}

func (d *Deps) handleExportOrganizationsCSV(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgs, err := d.queryUserOrganizations(r, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to export organizations")
		return
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"id", "name", "slug", "plan", "role", "created_at"})
	for _, o := range orgs {
		_ = cw.Write([]string{
			strconv.FormatInt(o.ID, 10), o.Name, o.Slug, o.Plan, o.MyRole, o.CreatedAt.Format("2006-01-02T15:04:05Z"),
		})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="organizations.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
