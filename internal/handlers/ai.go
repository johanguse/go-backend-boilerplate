package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
	"github.com/johanguse/go-backend-boilerplate/internal/services"
)

// MountAIRoutes mounts /chat/stream, /ai-content/*, /ai-analytics/*, and /ai-usage/* endpoints.
func (d *Deps) MountAIRoutes(r chi.Router) {
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)

		// Streaming AI Chat (SSE)
		authed.Post("/chat/stream", d.handleChatStream)

		// AI Content Generation & Templates
		authed.Route("/ai-content", func(cr chi.Router) {
			cr.Get("/", d.handleAIContentInfo)
			cr.Get("/templates", d.handleListTemplates)
			cr.Post("/templates", d.handleCreateTemplate)
			cr.Get("/templates/{templateId}", d.handleGetTemplate)
			cr.Put("/templates/{templateId}", d.handleUpdateTemplate)
			cr.Delete("/templates/{templateId}", d.handleDeleteTemplate)
			cr.Post("/generate", d.handleGenerateContent)
			cr.Get("/generations", d.handleListGenerations)
			cr.Get("/stats", d.handleAIContentStats)
		})

		// AI Analytics
		authed.Route("/ai-analytics", func(ar chi.Router) {
			ar.Post("/query", d.handleAIAnalyticsQuery)
			ar.Get("/queries", d.handleListAIAnalyticsQueries)
			ar.Get("/stats", d.handleAIAnalyticsStats)
			ar.Get("/insights", d.handleAIAnalyticsInsights)
		})

		// AI Usage & Dashboard Summaries
		authed.Get("/ai-usage/dashboard", d.handleAIUsageSummary)
		authed.Get("/ai-dashboard/overview", d.handleAIUsageSummary)
	})
}

func (d *Deps) primaryOrgID(r *http.Request, userID int64) int64 {
	if raw := r.URL.Query().Get("organization_id"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			if _, err := d.getOrgMemberRole(r.Context(), id, userID); err == nil {
				return id
			}
		}
	}
	var orgID int64
	_ = d.Pool.QueryRow(r.Context(), `
		SELECT organization_id FROM organization_members WHERE user_id = $1 ORDER BY created_at ASC LIMIT 1
	`, userID).Scan(&orgID)
	return orgID
}

func (d *Deps) handleChatStream(w http.ResponseWriter, r *http.Request) {
	if d.AI == nil || !d.AI.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "AI provider is not configured (set AI_API_KEY)")
		return
	}
	var body struct {
		Messages []services.ChatMessage `json:"messages"`
		Prompt   string                 `json:"prompt"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	msgs := body.Messages
	if len(msgs) == 0 && strings.TrimSpace(body.Prompt) != "" {
		msgs = []services.ChatMessage{{Role: "user", Content: body.Prompt}}
	}
	if len(msgs) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "messages or prompt is required")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteError(w, http.StatusInternalServerError, "Streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	err := d.AI.Stream(r.Context(), msgs, func(chunk string) error {
		payload, _ := json.Marshal(map[string]string{"content": chunk})
		if _, wErr := fmt.Fprintf(w, "data: %s\n\n", payload); wErr != nil {
			return wErr
		}
		flusher.Flush()
		return nil
	})
	if err != nil {
		errPayload, _ := json.Marshal(map[string]string{"error": err.Error()})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", errPayload)
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func (d *Deps) handleAIContentInfo(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"service":         "AI Content Generation",
		"status":          "available",
		"ai_configured":   d.AI != nil && d.AI.Enabled(),
		"organization_id": orgID,
	})
}

func (d *Deps) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	if orgID == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}, "total": 0})
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, organization_id, user_id, name, template_type, prompt_template, settings, created_at, updated_at
		FROM ai_content_templates WHERE organization_id = $1 ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list templates")
		return
	}
	defer rows.Close()
	items := []models.AIContentTemplate{}
	for rows.Next() {
		var tpl models.AIContentTemplate
		if rows.Scan(&tpl.ID, &tpl.OrganizationID, &tpl.UserID, &tpl.Name, &tpl.TemplateType, &tpl.PromptTemplate, &tpl.Settings, &tpl.CreatedAt, &tpl.UpdatedAt) == nil {
			items = append(items, tpl)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (d *Deps) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	if orgID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "User must belong to an organization")
		return
	}
	var body struct {
		Name           string          `json:"name"`
		TemplateType   string          `json:"template_type"`
		PromptTemplate string          `json:"prompt_template"`
		Settings       json.RawMessage `json:"settings"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || strings.TrimSpace(body.Name) == "" || strings.TrimSpace(body.PromptTemplate) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "name and prompt_template are required")
		return
	}
	if body.TemplateType == "" {
		body.TemplateType = "general"
	}
	if len(body.Settings) == 0 {
		body.Settings = json.RawMessage(`{}`)
	}
	var tpl models.AIContentTemplate
	err := d.Pool.QueryRow(r.Context(), `
		INSERT INTO ai_content_templates (organization_id, user_id, name, template_type, prompt_template, settings)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, organization_id, user_id, name, template_type, prompt_template, settings, created_at, updated_at
	`, orgID, user.ID, strings.TrimSpace(body.Name), body.TemplateType, body.PromptTemplate, body.Settings).Scan(
		&tpl.ID, &tpl.OrganizationID, &tpl.UserID, &tpl.Name, &tpl.TemplateType, &tpl.PromptTemplate, &tpl.Settings, &tpl.CreatedAt, &tpl.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to create template")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, tpl)
}

func (d *Deps) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	id, err := strconv.ParseInt(chi.URLParam(r, "templateId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid template ID")
		return
	}
	var tpl models.AIContentTemplate
	err = d.Pool.QueryRow(r.Context(), `
		SELECT id, organization_id, user_id, name, template_type, prompt_template, settings, created_at, updated_at
		FROM ai_content_templates WHERE id = $1 AND organization_id = $2
	`, id, orgID).Scan(&tpl.ID, &tpl.OrganizationID, &tpl.UserID, &tpl.Name, &tpl.TemplateType, &tpl.PromptTemplate, &tpl.Settings, &tpl.CreatedAt, &tpl.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Template not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, tpl)
}

func (d *Deps) handleUpdateTemplate(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	id, err := strconv.ParseInt(chi.URLParam(r, "templateId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid template ID")
		return
	}
	var body struct {
		Name           *string         `json:"name"`
		TemplateType   *string         `json:"template_type"`
		PromptTemplate *string         `json:"prompt_template"`
		Settings       json.RawMessage `json:"settings"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	var settings any
	if len(body.Settings) > 0 {
		settings = body.Settings
	}
	var tpl models.AIContentTemplate
	err = d.Pool.QueryRow(r.Context(), `
		UPDATE ai_content_templates SET
			name = COALESCE($1, name),
			template_type = COALESCE($2, template_type),
			prompt_template = COALESCE($3, prompt_template),
			settings = COALESCE($4, settings),
			updated_at = NOW()
		WHERE id = $5 AND organization_id = $6
		RETURNING id, organization_id, user_id, name, template_type, prompt_template, settings, created_at, updated_at
	`, body.Name, body.TemplateType, body.PromptTemplate, settings, id, orgID).Scan(
		&tpl.ID, &tpl.OrganizationID, &tpl.UserID, &tpl.Name, &tpl.TemplateType, &tpl.PromptTemplate, &tpl.Settings, &tpl.CreatedAt, &tpl.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Template not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, tpl)
}

func (d *Deps) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	id, err := strconv.ParseInt(chi.URLParam(r, "templateId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid template ID")
		return
	}
	_, _ = d.Pool.Exec(r.Context(), `DELETE FROM ai_content_templates WHERE id = $1 AND organization_id = $2`, id, orgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleGenerateContent(w http.ResponseWriter, r *http.Request) {
	if d.AI == nil || !d.AI.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "AI provider is not configured (set AI_API_KEY)")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	if orgID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "User must belong to an organization")
		return
	}
	var body struct {
		TemplateID *int64 `json:"template_id"`
		Prompt     string `json:"prompt"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || strings.TrimSpace(body.Prompt) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	if body.TemplateID != nil {
		var tplExists int
		if err := d.Pool.QueryRow(r.Context(), `
			SELECT 1 FROM ai_content_templates WHERE id = $1 AND organization_id = $2
		`, *body.TemplateID, orgID).Scan(&tplExists); err != nil {
			httpx.WriteError(w, http.StatusNotFound, "Template not found in this organization")
			return
		}
	}
	output, tokens, err := d.AI.Complete(r.Context(), "You are a concise, high-quality SaaS content assistant.", body.Prompt)
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}
	var gen models.AIContentGeneration
	err = d.Pool.QueryRow(r.Context(), `
		INSERT INTO ai_content_generations (organization_id, user_id, template_id, prompt, output, model, tokens_used)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, organization_id, user_id, template_id, prompt, output, model, tokens_used, created_at
	`, orgID, user.ID, body.TemplateID, body.Prompt, output, d.AI.Model, tokens).Scan(
		&gen.ID, &gen.OrganizationID, &gen.UserID, &gen.TemplateID, &gen.Prompt, &gen.Output, &gen.Model, &gen.TokensUsed, &gen.CreatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to persist generation")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, gen)
}

func (d *Deps) handleListGenerations(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, organization_id, user_id, template_id, prompt, output, model, tokens_used, created_at
		FROM ai_content_generations WHERE organization_id = $1 ORDER BY created_at DESC LIMIT 50
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list generations")
		return
	}
	defer rows.Close()
	items := []models.AIContentGeneration{}
	for rows.Next() {
		var g models.AIContentGeneration
		if rows.Scan(&g.ID, &g.OrganizationID, &g.UserID, &g.TemplateID, &g.Prompt, &g.Output, &g.Model, &g.TokensUsed, &g.CreatedAt) == nil {
			items = append(items, g)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (d *Deps) handleAIContentStats(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	var tplCount, genCount, totalTokens int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM ai_content_templates WHERE organization_id = $1`, orgID).Scan(&tplCount)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*), COALESCE(SUM(tokens_used), 0) FROM ai_content_generations WHERE organization_id = $1`, orgID).Scan(&genCount, &totalTokens)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"templates_count":   tplCount,
		"generations_count": genCount,
		"total_tokens":      totalTokens,
	})
}

func (d *Deps) handleAIAnalyticsQuery(w http.ResponseWriter, r *http.Request) {
	if d.AI == nil || !d.AI.Enabled() {
		httpx.WriteError(w, http.StatusServiceUnavailable, "AI provider is not configured (set AI_API_KEY)")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	if orgID == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "User must belong to an organization")
		return
	}
	var body struct {
		Question string `json:"question"`
		Query    string `json:"query"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	question := strings.TrimSpace(body.Question)
	if question == "" {
		question = strings.TrimSpace(body.Query)
	}
	if question == "" {
		httpx.WriteError(w, http.StatusBadRequest, "question is required")
		return
	}
	var projCount, memberCount int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM projects WHERE organization_id = $1`, orgID).Scan(&projCount)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM organization_members WHERE organization_id = $1`, orgID).Scan(&memberCount)

	sys := fmt.Sprintf("You are a SaaS analytics assistant. Workspace snapshot: %d projects, %d members.", projCount, memberCount)
	answer, tokens, err := d.AI.Complete(r.Context(), sys, question)
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}
	var q models.AIAnalyticsQuery
	err = d.Pool.QueryRow(r.Context(), `
		INSERT INTO ai_analytics_queries (organization_id, user_id, question, answer, model, tokens_used)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, organization_id, user_id, question, answer, model, tokens_used, created_at
	`, orgID, user.ID, question, answer, d.AI.Model, tokens).Scan(
		&q.ID, &q.OrganizationID, &q.UserID, &q.Question, &q.Answer, &q.Model, &q.TokensUsed, &q.CreatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to persist analytics query")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, q)
}

func (d *Deps) handleListAIAnalyticsQueries(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, organization_id, user_id, question, answer, model, tokens_used, created_at
		FROM ai_analytics_queries WHERE organization_id = $1 ORDER BY created_at DESC LIMIT 50
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list analytics queries")
		return
	}
	defer rows.Close()
	items := []models.AIAnalyticsQuery{}
	for rows.Next() {
		var q models.AIAnalyticsQuery
		if rows.Scan(&q.ID, &q.OrganizationID, &q.UserID, &q.Question, &q.Answer, &q.Model, &q.TokensUsed, &q.CreatedAt) == nil {
			items = append(items, q)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (d *Deps) handleAIAnalyticsStats(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	var count, tokens int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*), COALESCE(SUM(tokens_used), 0) FROM ai_analytics_queries WHERE organization_id = $1`, orgID).Scan(&count, &tokens)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"queries_count": count,
		"total_tokens":  tokens,
	})
}

func (d *Deps) handleAIAnalyticsInsights(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	var projCount, memberCount int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM projects WHERE organization_id = $1`, orgID).Scan(&projCount)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM organization_members WHERE organization_id = $1`, orgID).Scan(&memberCount)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"organization_id": orgID,
		"insights": []map[string]any{
			{"title": "Active Projects", "value": projCount},
			{"title": "Team Members", "value": memberCount},
		},
	})
}

func (d *Deps) handleAIUsageSummary(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID := d.primaryOrgID(r, user.ID)
	var contentCount, contentTokens, analyticsCount, analyticsTokens int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*), COALESCE(SUM(tokens_used), 0) FROM ai_content_generations WHERE organization_id = $1`, orgID).Scan(&contentCount, &contentTokens)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*), COALESCE(SUM(tokens_used), 0) FROM ai_analytics_queries WHERE organization_id = $1`, orgID).Scan(&analyticsCount, &analyticsTokens)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"organization_id":     orgID,
		"content_generations": contentCount,
		"analytics_queries":   analyticsCount,
		"total_tokens_used":   contentTokens + analyticsTokens,
		"ai_provider_enabled": d.AI != nil && d.AI.Enabled(),
		"configured_model":    d.Cfg.AIModel,
	})
}
