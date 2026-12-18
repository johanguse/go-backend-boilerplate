package handlers

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

// MountProjectRoutes attaches /api/v1/projects CRUD + export endpoints.
func (d *Deps) MountProjectRoutes(r chi.Router) {
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)
		authed.Route("/projects", func(pr chi.Router) {
			pr.Get("/", d.handleListProjects)
			pr.Post("/", d.handleCreateProject)
			pr.Get("/export/json", d.handleExportProjectsJSON)
			pr.Get("/export/csv", d.handleExportProjectsCSV)
			pr.Get("/{id}", d.handleGetProject)
			pr.Put("/{id}", d.handleUpdateProject)
			pr.Delete("/{id}", d.handleDeleteProject)
		})
	})
}

func (d *Deps) listUserProjects(r *http.Request, userID int64, orgIDFilter int64) ([]models.Project, error) {
	query := `
		SELECT p.id, p.organization_id, p.created_by, p.name, p.description, p.status, p.created_at, p.updated_at
		FROM projects p
		INNER JOIN organization_members om ON om.organization_id = p.organization_id
		WHERE om.user_id = $1
	`
	args := []any{userID}
	if orgIDFilter > 0 {
		query += ` AND p.organization_id = $2`
		args = append(args, orgIDFilter)
	}
	query += ` ORDER BY p.created_at DESC`

	rows, err := d.Pool.Query(r.Context(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := []models.Project{}
	for rows.Next() {
		var p models.Project
		if rows.Scan(&p.ID, &p.OrganizationID, &p.CreatedBy, &p.Name, &p.Description, &p.Status, &p.CreatedAt, &p.UpdatedAt) == nil {
			list = append(list, p)
		}
	}
	return list, nil
}

func (d *Deps) handleListProjects(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, _ := strconv.ParseInt(r.URL.Query().Get("organization_id"), 10, 64)
	projects, err := d.listUserProjects(r, user.ID, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list projects")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, projects)
}

func (d *Deps) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		OrganizationID int64   `json:"organization_id"`
		Name           string  `json:"name"`
		Description    *string `json:"description"`
		Status         string  `json:"status"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "Project name is required")
		return
	}
	if body.OrganizationID == 0 {
		_ = d.Pool.QueryRow(r.Context(), `
			SELECT organization_id FROM organization_members WHERE user_id = $1 ORDER BY created_at ASC LIMIT 1
		`, user.ID).Scan(&body.OrganizationID)
	}
	if body.OrganizationID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "organization_id is required")
		return
	}
	if _, err := d.getOrgMemberRole(r.Context(), body.OrganizationID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Not a member of this organization")
		return
	}
	if body.Status == "" {
		body.Status = "active"
	}

	var p models.Project
	err := d.Pool.QueryRow(r.Context(), `
		INSERT INTO projects (organization_id, created_by, name, description, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, organization_id, created_by, name, description, status, created_at, updated_at
	`, body.OrganizationID, user.ID, strings.TrimSpace(body.Name), body.Description, body.Status).Scan(
		&p.ID, &p.OrganizationID, &p.CreatedBy, &p.Name, &p.Description, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to create project")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `
		UPDATE organization_subscriptions SET current_projects_count = (
			SELECT COUNT(*) FROM projects WHERE organization_id = $1
		), updated_at = NOW() WHERE organization_id = $1
	`, body.OrganizationID)
	httpx.WriteJSON(w, http.StatusCreated, p)
}

func (d *Deps) handleGetProject(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid project ID")
		return
	}
	var p models.Project
	err = d.Pool.QueryRow(r.Context(), `
		SELECT p.id, p.organization_id, p.created_by, p.name, p.description, p.status, p.created_at, p.updated_at
		FROM projects p
		INNER JOIN organization_members om ON om.organization_id = p.organization_id
		WHERE p.id = $1 AND om.user_id = $2
	`, id, user.ID).Scan(&p.ID, &p.OrganizationID, &p.CreatedBy, &p.Name, &p.Description, &p.Status, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Project not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (d *Deps) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid project ID")
		return
	}
	var body struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Status      *string `json:"status"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	var p models.Project
	err = d.Pool.QueryRow(r.Context(), `
		UPDATE projects p SET
			name = COALESCE($1, p.name),
			description = COALESCE($2, p.description),
			status = COALESCE($3, p.status),
			updated_at = NOW()
		FROM organization_members om
		WHERE p.id = $4 AND om.organization_id = p.organization_id AND om.user_id = $5
		RETURNING p.id, p.organization_id, p.created_by, p.name, p.description, p.status, p.created_at, p.updated_at
	`, body.Name, body.Description, body.Status, id, user.ID).Scan(
		&p.ID, &p.OrganizationID, &p.CreatedBy, &p.Name, &p.Description, &p.Status, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Project not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (d *Deps) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid project ID")
		return
	}
	var orgID int64
	err = d.Pool.QueryRow(r.Context(), `
		DELETE FROM projects p
		USING organization_members om
		WHERE p.id = $1 AND om.organization_id = p.organization_id AND om.user_id = $2
		RETURNING p.organization_id
	`, id, user.ID).Scan(&orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Project not found")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `
		UPDATE organization_subscriptions SET current_projects_count = (
			SELECT COUNT(*) FROM projects WHERE organization_id = $1
		), updated_at = NOW() WHERE organization_id = $1
	`, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleExportProjectsJSON(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	projects, err := d.listUserProjects(r, user.ID, 0)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to export projects")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="projects.json"`)
	httpx.WriteJSON(w, http.StatusOK, projects)
}

func (d *Deps) handleExportProjectsCSV(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	projects, err := d.listUserProjects(r, user.ID, 0)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to export projects")
		return
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"id", "organization_id", "name", "status", "created_at"})
	for _, p := range projects {
		_ = cw.Write([]string{
			strconv.FormatInt(p.ID, 10),
			strconv.FormatInt(p.OrganizationID, 10),
			p.Name,
			p.Status,
			p.CreatedAt.Format("2006-01-02T15:04:05Z"),
		})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="projects.csv"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
