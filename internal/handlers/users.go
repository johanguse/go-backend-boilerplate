package handlers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
)

// MountUserRoutes attaches profile (/me, /users/me) and onboarding endpoints.
func (d *Deps) MountUserRoutes(r chi.Router) {
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)

		// Profile aliases (FastAPI + Bun/Hono parity)
		authed.Get("/me", d.handleGetMe)
		authed.Patch("/me", d.handleUpdateMe)
		authed.Delete("/me/image", d.handleDeleteAvatar)
		authed.Post("/me/upload-image", d.handleUploadAvatar)

		authed.Get("/users/me", d.handleGetMe)
		authed.Patch("/users/me", d.handleUpdateMe)
		authed.Post("/users/me/push-token", d.handleUpdatePushToken)
		authed.Post("/users/me/change-password", d.handleChangePassword)
		authed.Post("/users/profile/image", d.handleUploadAvatar)
		authed.Delete("/users/profile/image", d.handleDeleteAvatar)

		// Onboarding (mounted both at /onboarding/* and /auth/onboarding/*)
		for _, prefix := range []string{"/onboarding", "/auth/onboarding"} {
			authed.Route(prefix, func(or chi.Router) {
				or.Get("/status", d.handleOnboardingStatus)
				or.Patch("/profile", d.handleUpdateMe)
				or.Post("/organization", d.handleCreateOrganization)
				or.Patch("/step", d.handleOnboardingStep)
				or.Post("/complete", d.handleOnboardingComplete)
			})
		}
	})
}

func (d *Deps) handleGetMe(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, middleware.UserFromContext(r.Context()))
}

func (d *Deps) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		Name              *string `json:"name"`
		Company           *string `json:"company"`
		JobTitle          *string `json:"job_title"`
		Country           *string `json:"country"`
		Phone             *string `json:"phone"`
		Bio               *string `json:"bio"`
		Website           *string `json:"website"`
		TaxID             *string `json:"tax_id"`
		CompanyName       *string `json:"company_name"`
		AddressStreet     *string `json:"address_street"`
		AddressCity       *string `json:"address_city"`
		AddressState      *string `json:"address_state"`
		AddressPostalCode *string `json:"address_postal_code"`
		Image             *string `json:"image"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	updated, err := scanUser(d.Pool.QueryRow(r.Context(), `
		UPDATE users SET
			name = COALESCE($1, name),
			company = COALESCE($2, company),
			job_title = COALESCE($3, job_title),
			country = COALESCE($4, country),
			phone = COALESCE($5, phone),
			bio = COALESCE($6, bio),
			website = COALESCE($7, website),
			tax_id = COALESCE($8, tax_id),
			company_name = COALESCE($9, company_name),
			address_street = COALESCE($10, address_street),
			address_city = COALESCE($11, address_city),
			address_state = COALESCE($12, address_state),
			address_postal_code = COALESCE($13, address_postal_code),
			image = COALESCE($14, image),
			updated_at = NOW()
		WHERE id = $15
		RETURNING `+userSelectCols,
		body.Name, body.Company, body.JobTitle, body.Country, body.Phone,
		body.Bio, body.Website, body.TaxID, body.CompanyName,
		body.AddressStreet, body.AddressCity, body.AddressState,
		body.AddressPostalCode, body.Image, user.ID,
	))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to update profile")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (d *Deps) handleUpdatePushToken(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		PushToken string `json:"push_token"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	_, err := d.Pool.Exec(r.Context(), `UPDATE users SET push_token = $1, updated_at = NOW() WHERE id = $2`, strings.TrimSpace(body.PushToken), user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to save push token")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleDeleteAvatar(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	_, err := d.Pool.Exec(r.Context(), `UPDATE users SET image = NULL, updated_at = NOW() WHERE id = $1`, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to remove image")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleUploadAvatar(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage (R2/S3) is not configured")
		return
	}
	if err := r.ParseMultipartForm(5 << 20); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Multipart form error (max 5MB)")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Missing 'file' field")
		return
	}
	defer func() { _ = file.Close() }()

	key, publicURL, err := d.Storage.Upload(r.Context(), fmt.Sprintf("avatars/user-%d", user.ID), header.Filename, header.Header.Get("Content-Type"), file)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to upload avatar")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `UPDATE users SET image = $1, updated_at = NOW() WHERE id = $2`, publicURL, user.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"key": key, "url": publicURL, "image": publicURL})
}

func (d *Deps) handleOnboardingStatus(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var orgCount int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM organization_members WHERE user_id = $1`, user.ID).Scan(&orgCount)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"onboarding_completed": user.OnboardingCompleted,
		"onboarding_step":      user.OnboardingStep,
		"has_organization":     orgCount > 0,
	})
}

func (d *Deps) handleOnboardingStep(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		Step int `json:"step"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	_, err := d.Pool.Exec(r.Context(), `UPDATE users SET onboarding_step = $1, updated_at = NOW() WHERE id = $2`, body.Step, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to update onboarding step")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"onboarding_step": body.Step})
}

func (d *Deps) handleOnboardingComplete(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	_, err := d.Pool.Exec(r.Context(), `UPDATE users SET onboarding_completed = TRUE, updated_at = NOW() WHERE id = $1`, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to complete onboarding")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "onboarding_completed": true})
}
