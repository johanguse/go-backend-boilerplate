package handlers

import (
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

func userUploadPrefix(userID int64) string {
	return fmt.Sprintf("uploads/user-%d", userID)
}

func sanitizeUploadFolder(raw string, user *models.User) (string, bool) {
	base := userUploadPrefix(user.ID)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return base, true
	}
	if strings.Contains(trimmed, `\`) || strings.Contains(trimmed, "..") {
		return "", false
	}
	cleaned := strings.Trim(path.Clean("/"+trimmed), "/")
	if cleaned == "" || cleaned == "." {
		return base, true
	}
	if user.IsSuperuser || user.Role == "admin" {
		return cleaned, true
	}
	if cleaned == base || strings.HasPrefix(cleaned, base+"/") {
		return cleaned, true
	}
	return base + "/" + cleaned, true
}

func canAccessUploadKey(key string, user *models.User) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, `\`) || strings.Contains(trimmed, "..") {
		return false
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+trimmed), "/")
	if cleaned != trimmed {
		return false
	}
	if user.IsSuperuser || user.Role == "admin" {
		return true
	}
	prefix := userUploadPrefix(user.ID) + "/"
	return strings.HasPrefix(cleaned, prefix)
}

// MountUploadRoutes mounts /api/v1/uploads endpoints backed by R2/S3.
func (d *Deps) MountUploadRoutes(r chi.Router) {
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)
		authed.Route("/uploads", func(ur chi.Router) {
			ur.Post("/", d.handleDirectUpload)
			ur.Post("/file", d.handleDirectUpload)
			ur.Delete("/file", d.handleDeleteUploadByQuery)
			ur.Delete("/{key}", d.handleDeleteUploadByParam)
			ur.Get("/{key}/url", d.handleGetDownloadURLParam)
			ur.Post("/presigned-url", d.handlePresignedUploadURL)
			ur.Post("/download-url", d.handlePresignedDownloadURL)
		})
	})
}

func (d *Deps) handleDirectUpload(w http.ResponseWriter, r *http.Request) {
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
	if err := r.ParseMultipartForm(20 << 20); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Multipart upload failed (max 20MB)")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Missing 'file' field")
		return
	}
	defer func() { _ = file.Close() }()
	folder, ok := sanitizeUploadFolder(r.FormValue("folder"), user)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid upload folder")
		return
	}
	key, url, err := d.Storage.Upload(r.Context(), folder, header.Filename, header.Header.Get("Content-Type"), file)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to upload file")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"key": key, "url": url})
}

func (d *Deps) handlePresignedUploadURL(w http.ResponseWriter, r *http.Request) {
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	var body struct {
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
		Folder      string `json:"folder"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.Filename == "" {
		httpx.WriteError(w, http.StatusBadRequest, "filename is required")
		return
	}
	folder, ok := sanitizeUploadFolder(body.Folder, user)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid upload folder")
		return
	}
	key := fmt.Sprintf("%s/%s%s", strings.Trim(folder, "/"), uuid.NewString(), strings.ToLower(filepath.Ext(body.Filename)))
	url, err := d.Storage.PresignPut(r.Context(), key, body.ContentType, 15*time.Minute)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to generate presigned URL")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"key":        key,
		"upload_url": url,
		"public_url": d.Storage.PublicURL(key),
	})
}

func (d *Deps) handlePresignedDownloadURL(w http.ResponseWriter, r *http.Request) {
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	var body struct {
		Key string `json:"key"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.Key == "" {
		httpx.WriteError(w, http.StatusBadRequest, "key is required")
		return
	}
	if !canAccessUploadKey(body.Key, user) {
		httpx.WriteError(w, http.StatusForbidden, "Access denied for this object key")
		return
	}
	url, err := d.Storage.PresignGet(r.Context(), body.Key, 15*time.Minute)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to generate download URL")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"url": url})
}

func (d *Deps) handleGetDownloadURLParam(w http.ResponseWriter, r *http.Request) {
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	key := chi.URLParam(r, "key")
	if !canAccessUploadKey(key, user) {
		httpx.WriteError(w, http.StatusForbidden, "Access denied for this object key")
		return
	}
	url, err := d.Storage.PresignGet(r.Context(), key, 15*time.Minute)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to generate download URL")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"url": url})
}

func (d *Deps) handleDeleteUploadByParam(w http.ResponseWriter, r *http.Request) {
	d.deleteUpload(w, r, chi.URLParam(r, "key"))
}

func (d *Deps) handleDeleteUploadByQuery(w http.ResponseWriter, r *http.Request) {
	d.deleteUpload(w, r, r.URL.Query().Get("key"))
}

func (d *Deps) deleteUpload(w http.ResponseWriter, r *http.Request, key string) {
	if d.Storage == nil || !d.Storage.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Object storage is not configured")
		return
	}
	if strings.TrimSpace(key) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "key is required")
		return
	}
	user := middleware.UserFromContext(r.Context())
	if !canAccessUploadKey(key, user) {
		httpx.WriteError(w, http.StatusForbidden, "Access denied for this object key")
		return
	}
	if err := d.Storage.Delete(r.Context(), key); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to delete file")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}
