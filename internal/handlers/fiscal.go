package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/johanguse/go-backend-boilerplate/internal/fiscal"
	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

// MountFiscalRoutes attaches opt-in Brazilian tax info & NFS-e routes under /api/v1/fiscal.
func (d *Deps) MountFiscalRoutes(r chi.Router) {
	if !d.Cfg.FiscalEnabled {
		return
	}

	r.Route("/fiscal", func(fr chi.Router) {
		fr.Get("/brazilian-states", func(w http.ResponseWriter, _ *http.Request) {
			httpx.WriteJSON(w, http.StatusOK, fiscal.BrazilianStates)
		})
		fr.Get("/validate-cpf-cnpj/{document}", func(w http.ResponseWriter, r *http.Request) {
			doc := chi.URLParam(r, "document")
			docType, valid := fiscal.ValidateCPFCNPJ(doc)
			httpx.WriteJSON(w, http.StatusOK, map[string]any{
				"document": fiscal.CleanDigits(doc),
				"type":     docType,
				"valid":    valid,
			})
		})
		fr.Post("/webhook", d.handleFiscalWebhook)

		fr.Group(func(authed chi.Router) {
			authed.Use(d.Auth.Require)
			authed.Get("/tax-info", d.handleGetTaxInfo)
			authed.Post("/tax-info", d.handleUpsertTaxInfo)
			authed.Put("/tax-info", d.handleUpsertTaxInfo)
			authed.Delete("/tax-info", d.handleDeleteTaxInfo)
			authed.Get("/nfse", d.handleListNFSe)
			authed.Get("/nfse/{id}", d.handleGetNFSe)
		})
	})
}

func (d *Deps) handleGetTaxInfo(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var info models.FiscalTaxInfo
	err := d.Pool.QueryRow(r.Context(), `
		SELECT id, user_id, cpf_cnpj, full_name, email, phone,
		       address_street, address_number, address_complement, address_neighborhood,
		       address_city, address_city_code, address_state, address_postal_code,
		       created_at, updated_at
		FROM fiscal_tax_info WHERE user_id = $1
	`, user.ID).Scan(
		&info.ID, &info.UserID, &info.CPFCNPJ, &info.FullName, &info.Email, &info.Phone,
		&info.AddressStreet, &info.AddressNumber, &info.AddressComplement, &info.AddressNeighborhood,
		&info.AddressCity, &info.AddressCityCode, &info.AddressState, &info.AddressPostalCode,
		&info.CreatedAt, &info.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Tax info not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, info)
}

func (d *Deps) handleUpsertTaxInfo(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	var body struct {
		CPFCNPJ             string  `json:"cpf_cnpj"`
		FullName            string  `json:"full_name"`
		Email               string  `json:"email"`
		Phone               *string `json:"phone"`
		AddressStreet       string  `json:"address_street"`
		AddressNumber       string  `json:"address_number"`
		AddressComplement   *string `json:"address_complement"`
		AddressNeighborhood string  `json:"address_neighborhood"`
		AddressCity         string  `json:"address_city"`
		AddressCityCode     *string `json:"address_city_code"`
		AddressState        string  `json:"address_state"`
		AddressPostalCode   string  `json:"address_postal_code"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if _, valid := fiscal.ValidateCPFCNPJ(body.CPFCNPJ); !valid {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid CPF or CNPJ")
		return
	}
	var info models.FiscalTaxInfo
	err := d.Pool.QueryRow(r.Context(), `
		INSERT INTO fiscal_tax_info
			(user_id, cpf_cnpj, full_name, email, phone, address_street, address_number, address_complement,
			 address_neighborhood, address_city, address_city_code, address_state, address_postal_code)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (user_id) DO UPDATE SET
			cpf_cnpj = EXCLUDED.cpf_cnpj,
			full_name = EXCLUDED.full_name,
			email = EXCLUDED.email,
			phone = EXCLUDED.phone,
			address_street = EXCLUDED.address_street,
			address_number = EXCLUDED.address_number,
			address_complement = EXCLUDED.address_complement,
			address_neighborhood = EXCLUDED.address_neighborhood,
			address_city = EXCLUDED.address_city,
			address_city_code = EXCLUDED.address_city_code,
			address_state = EXCLUDED.address_state,
			address_postal_code = EXCLUDED.address_postal_code,
			updated_at = NOW()
		RETURNING id, user_id, cpf_cnpj, full_name, email, phone,
		          address_street, address_number, address_complement, address_neighborhood,
		          address_city, address_city_code, address_state, address_postal_code,
		          created_at, updated_at
	`, user.ID, fiscal.CleanDigits(body.CPFCNPJ), strings.TrimSpace(body.FullName), strings.TrimSpace(body.Email),
		body.Phone, body.AddressStreet, body.AddressNumber, body.AddressComplement,
		body.AddressNeighborhood, body.AddressCity, body.AddressCityCode, strings.ToUpper(body.AddressState),
		fiscal.CleanDigits(body.AddressPostalCode),
	).Scan(
		&info.ID, &info.UserID, &info.CPFCNPJ, &info.FullName, &info.Email, &info.Phone,
		&info.AddressStreet, &info.AddressNumber, &info.AddressComplement, &info.AddressNeighborhood,
		&info.AddressCity, &info.AddressCityCode, &info.AddressState, &info.AddressPostalCode,
		&info.CreatedAt, &info.UpdatedAt,
	)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to save tax info")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, info)
}

func (d *Deps) handleDeleteTaxInfo(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	_, _ = d.Pool.Exec(r.Context(), `DELETE FROM fiscal_tax_info WHERE user_id = $1`, user.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (d *Deps) handleListNFSe(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, user_id, external_id, status, amount_cents, description, pdf_url, xml_url, issued_at, created_at, updated_at
		FROM fiscal_nfse_invoices WHERE user_id = $1 ORDER BY created_at DESC
	`, user.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to list NFS-e invoices")
		return
	}
	defer rows.Close()
	items := []models.FiscalNFSeInvoice{}
	for rows.Next() {
		var inv models.FiscalNFSeInvoice
		if rows.Scan(&inv.ID, &inv.UserID, &inv.ExternalID, &inv.Status, &inv.AmountCents, &inv.Description, &inv.PDFURL, &inv.XMLURL, &inv.IssuedAt, &inv.CreatedAt, &inv.UpdatedAt) == nil {
			items = append(items, inv)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (d *Deps) handleGetNFSe(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid NFS-e ID")
		return
	}
	var inv models.FiscalNFSeInvoice
	err = d.Pool.QueryRow(r.Context(), `
		SELECT id, user_id, external_id, status, amount_cents, description, pdf_url, xml_url, issued_at, created_at, updated_at
		FROM fiscal_nfse_invoices WHERE id = $1 AND user_id = $2
	`, id, user.ID).Scan(&inv.ID, &inv.UserID, &inv.ExternalID, &inv.Status, &inv.AmountCents, &inv.Description, &inv.PDFURL, &inv.XMLURL, &inv.IssuedAt, &inv.CreatedAt, &inv.UpdatedAt)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "NFS-e invoice not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, inv)
}

func (d *Deps) handleFiscalWebhook(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.FiscalWebhookSecret == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Fiscal webhook secret is not configured")
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Failed to read webhook body")
		return
	}
	sig := strings.TrimPrefix(strings.TrimSpace(r.Header.Get("X-Webhook-Signature")), "sha256=")
	mac := hmac.New(sha256.New, []byte(d.Cfg.FiscalWebhookSecret))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(expected)) {
		httpx.WriteError(w, http.StatusUnauthorized, "Invalid fiscal webhook signature")
		return
	}
	var payload struct {
		ExternalID string  `json:"id"`
		Status     string  `json:"status"`
		PDFURL     *string `json:"pdf_url"`
		XMLURL     *string `json:"xml_url"`
	}
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if payload.ExternalID != "" {
		if _, err := d.Pool.Exec(r.Context(), `
			UPDATE fiscal_nfse_invoices
			SET status = COALESCE(NULLIF($1,''), status), pdf_url = COALESCE($2, pdf_url), xml_url = COALESCE($3, xml_url), updated_at = NOW()
			WHERE external_id = $4
		`, payload.Status, payload.PDFURL, payload.XMLURL, payload.ExternalID); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "Failed to update invoice status")
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"received": true})
}
