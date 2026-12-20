package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v82"
	billingportal "github.com/stripe/stripe-go/v82/billingportal/session"
	checkoutsession "github.com/stripe/stripe-go/v82/checkout/session"
	"github.com/stripe/stripe-go/v82/customer"
	"github.com/stripe/stripe-go/v82/invoice"
	"github.com/stripe/stripe-go/v82/promotioncode"
	"github.com/stripe/stripe-go/v82/subscription"
	"github.com/stripe/stripe-go/v82/webhook"

	"github.com/johanguse/go-backend-boilerplate/internal/billing"
	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

// MountSubscriptionRoutes mounts /api/v1/subscriptions, /api/v1/payments, and /api/v1/webhooks/stripe.
func (d *Deps) MountSubscriptionRoutes(r chi.Router) {
	if d.Cfg.StripeSecretKey != "" {
		stripe.Key = d.Cfg.StripeSecretKey
	}

	// Public plans catalog
	r.Get("/subscriptions/plans", d.handleListPlans)
	r.Get("/payments/plans", d.handleListPlans)

	// Signed Stripe webhook (no auth/CSRF — raw body verified via Stripe-Signature)
	r.Post("/webhooks/stripe", d.handleStripeWebhook)
	r.Post("/payments/webhook", d.handleStripeWebhook)

	// Authenticated organization subscription management
	r.Group(func(authed chi.Router) {
		authed.Use(d.Auth.Require)
		authed.Route("/subscriptions/organizations/{organizationId}", func(sr chi.Router) {
			sr.Get("/subscription", d.handleGetOrgSubscription)
			sr.Get("/usage", d.handleGetOrgUsage)
			sr.Get("/billing-history", d.handleGetBillingHistory)
			sr.Post("/checkout", d.handleCreateCheckout)
			sr.Post("/verify-checkout", d.handleVerifyCheckout)
			sr.Post("/change-plan/preview", d.handlePreviewPlanChange)
			sr.Post("/change-plan", d.handleChangePlan)
			sr.Post("/portal", d.handleCreateBillingPortal)
			sr.Post("/cancel", d.handleCancelSubscription)
		})
	})
}

func (d *Deps) handleListPlans(w http.ResponseWriter, r *http.Request) {
	rows, err := d.Pool.Query(r.Context(), `
		SELECT id, name, display_name, description,
		       price_monthly_usd, price_yearly_usd,
		       price_monthly_eur, price_yearly_eur,
		       price_monthly_gbp, price_yearly_gbp,
		       price_monthly_brl, price_yearly_brl,
		       stripe_price_id_monthly, stripe_price_id_yearly,
		       max_projects, max_users, max_storage_gb, features, is_popular, is_active
		FROM subscription_plans
		WHERE is_active = TRUE
		ORDER BY price_monthly_usd ASC
	`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to load plans")
		return
	}
	defer rows.Close()
	plans := []models.SubscriptionPlan{}
	for rows.Next() {
		var p models.SubscriptionPlan
		if rows.Scan(
			&p.ID, &p.Name, &p.DisplayName, &p.Description,
			&p.PriceMonthlyUSD, &p.PriceYearlyUSD,
			&p.PriceMonthlyEUR, &p.PriceYearlyEUR,
			&p.PriceMonthlyGBP, &p.PriceYearlyGBP,
			&p.PriceMonthlyBRL, &p.PriceYearlyBRL,
			&p.StripePriceIDMonthly, &p.StripePriceIDYearly,
			&p.MaxProjects, &p.MaxUsers, &p.MaxStorageGB, &p.Features, &p.IsPopular, &p.IsActive,
		) == nil {
			plans = append(plans, p)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, plans)
}

func (d *Deps) queryOrgSubscription(ctx context.Context, orgID int64) (*models.OrganizationSubscription, error) {
	var sub models.OrganizationSubscription
	var plan models.SubscriptionPlan
	err := d.Pool.QueryRow(ctx, `
		SELECT
			s.id, s.organization_id, s.plan_id, s.stripe_customer_id, s.stripe_subscription_id,
			s.status, s.billing_cycle, s.current_period_start, s.current_period_end,
			s.cancel_at_period_end, s.canceled_at, s.trial_start, s.trial_end,
			s.scheduled_plan_name, s.scheduled_billing_cycle, s.scheduled_change_at,
			s.last_stripe_event_created_at,
			s.current_users_count, s.current_projects_count, s.current_storage_gb,
			s.created_at, s.updated_at,
			p.id, p.name, p.display_name, p.description,
			p.price_monthly_usd, p.price_yearly_usd,
			p.stripe_price_id_monthly, p.stripe_price_id_yearly,
			p.max_projects, p.max_users, p.max_storage_gb, p.features, p.is_popular, p.is_active
		FROM organization_subscriptions s
		INNER JOIN subscription_plans p ON p.id = s.plan_id
		WHERE s.organization_id = $1
	`, orgID).Scan(
		&sub.ID, &sub.OrganizationID, &sub.PlanID, &sub.StripeCustomerID, &sub.StripeSubscriptionID,
		&sub.Status, &sub.BillingCycle, &sub.CurrentPeriodStart, &sub.CurrentPeriodEnd,
		&sub.CancelAtPeriodEnd, &sub.CanceledAt, &sub.TrialStart, &sub.TrialEnd,
		&sub.ScheduledPlanName, &sub.ScheduledBillingCycle, &sub.ScheduledChangeAt,
		&sub.LastStripeEventCreated,
		&sub.CurrentUsersCount, &sub.CurrentProjectsCount, &sub.CurrentStorageGB,
		&sub.CreatedAt, &sub.UpdatedAt,
		&plan.ID, &plan.Name, &plan.DisplayName, &plan.Description,
		&plan.PriceMonthlyUSD, &plan.PriceYearlyUSD,
		&plan.StripePriceIDMonthly, &plan.StripePriceIDYearly,
		&plan.MaxProjects, &plan.MaxUsers, &plan.MaxStorageGB, &plan.Features, &plan.IsPopular, &plan.IsActive,
	)
	if err != nil {
		return nil, err
	}
	sub.StripeManaged = sub.StripeSubscriptionID != nil && *sub.StripeSubscriptionID != ""
	sub.Plan = &plan
	return &sub, nil
}

func (d *Deps) handleGetOrgSubscription(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}
	sub, err := d.queryOrgSubscription(r.Context(), orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, "Subscription not found")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sub)
}

func (d *Deps) handleGetOrgUsage(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	if _, err := d.getOrgMemberRole(r.Context(), orgID, user.ID); err != nil && !user.IsSuperuser {
		httpx.WriteError(w, http.StatusForbidden, "Access denied")
		return
	}

	var projectsCount, usersCount int
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM projects WHERE organization_id = $1`, orgID).Scan(&projectsCount)
	_ = d.Pool.QueryRow(r.Context(), `SELECT COUNT(*) FROM organization_members WHERE organization_id = $1`, orgID).Scan(&usersCount)

	sub, err := d.queryOrgSubscription(r.Context(), orgID)
	if err != nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"organization_id":        orgID,
			"plan_name":              "free",
			"plan_display_name":      "Free",
			"status":                 "active",
			"max_projects":           2,
			"max_users":              3,
			"max_storage_gb":         1,
			"current_projects":       projectsCount,
			"current_users":          usersCount,
			"current_storage_gb":     0,
			"projects_usage_percent": pct(projectsCount, 2),
			"users_usage_percent":    pct(usersCount, 3),
			"storage_usage_percent":  0.0,
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"organization_id":        orgID,
		"plan_name":              sub.Plan.Name,
		"plan_display_name":      sub.Plan.DisplayName,
		"status":                 sub.Status,
		"trial_start":            sub.TrialStart,
		"trial_end":              sub.TrialEnd,
		"max_projects":           sub.Plan.MaxProjects,
		"max_users":              sub.Plan.MaxUsers,
		"max_storage_gb":         sub.Plan.MaxStorageGB,
		"current_projects":       projectsCount,
		"current_users":          usersCount,
		"current_storage_gb":     sub.CurrentStorageGB,
		"projects_usage_percent": pct(projectsCount, sub.Plan.MaxProjects),
		"users_usage_percent":    pct(usersCount, sub.Plan.MaxUsers),
		"storage_usage_percent":  pct(sub.CurrentStorageGB, sub.Plan.MaxStorageGB),
	})
}

func pct(cur, max int) float64 {
	if max <= 0 {
		return 0
	}
	v := (float64(cur) / float64(max)) * 100
	if v > 100 {
		return 100
	}
	return v
}

func (d *Deps) handleGetBillingHistory(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	rows, err := d.Pool.Query(r.Context(), `
		SELECT bh.id, bh.subscription_id, bh.stripe_invoice_id, bh.stripe_payment_intent_id,
		       bh.amount, bh.currency, bh.status, bh.invoice_date, bh.paid_at,
		       bh.invoice_url, bh.invoice_pdf, bh.description, bh.created_at
		FROM billing_history bh
		INNER JOIN organization_subscriptions s ON s.id = bh.subscription_id
		WHERE s.organization_id = $1
		ORDER BY bh.invoice_date DESC
		LIMIT 50
	`, orgID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to query billing history")
		return
	}
	defer rows.Close()
	items := []models.BillingHistoryItem{}
	for rows.Next() {
		var h models.BillingHistoryItem
		if rows.Scan(
			&h.ID, &h.SubscriptionID, &h.StripeInvoiceID, &h.StripePaymentIntentID,
			&h.Amount, &h.Currency, &h.Status, &h.InvoiceDate, &h.PaidAt,
			&h.InvoiceURL, &h.InvoicePDF, &h.Description, &h.CreatedAt,
		) == nil {
			items = append(items, h)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (d *Deps) resolvePlanAndPrice(ctx context.Context, planName, cycle, explicitPriceID string) (*models.SubscriptionPlan, string, error) {
	var p models.SubscriptionPlan
	var err error
	if planName != "" {
		err = d.Pool.QueryRow(ctx, `
			SELECT id, name, display_name, price_monthly_usd, price_yearly_usd,
			       stripe_price_id_monthly, stripe_price_id_yearly, max_projects, max_users, max_storage_gb
			FROM subscription_plans WHERE LOWER(name) = LOWER($1) AND is_active = TRUE
		`, planName).Scan(
			&p.ID, &p.Name, &p.DisplayName, &p.PriceMonthlyUSD, &p.PriceYearlyUSD,
			&p.StripePriceIDMonthly, &p.StripePriceIDYearly, &p.MaxProjects, &p.MaxUsers, &p.MaxStorageGB,
		)
	} else {
		err = d.Pool.QueryRow(ctx, `
			SELECT id, name, display_name, price_monthly_usd, price_yearly_usd,
			       stripe_price_id_monthly, stripe_price_id_yearly, max_projects, max_users, max_storage_gb
			FROM subscription_plans
			WHERE (stripe_price_id_monthly = $1 OR stripe_price_id_yearly = $1) AND is_active = TRUE
			LIMIT 1
		`, explicitPriceID).Scan(
			&p.ID, &p.Name, &p.DisplayName, &p.PriceMonthlyUSD, &p.PriceYearlyUSD,
			&p.StripePriceIDMonthly, &p.StripePriceIDYearly, &p.MaxProjects, &p.MaxUsers, &p.MaxStorageGB,
		)
	}
	if err != nil {
		return nil, "", fmt.Errorf("plan not found")
	}
	priceID := explicitPriceID
	if priceID != "" {
		matchesMonthly := p.StripePriceIDMonthly != nil && *p.StripePriceIDMonthly == priceID
		matchesYearly := p.StripePriceIDYearly != nil && *p.StripePriceIDYearly == priceID
		if !matchesMonthly && !matchesYearly {
			return &p, "", fmt.Errorf("price ID does not match plan %s", p.Name)
		}
	} else {
		if cycle == "yearly" && p.StripePriceIDYearly != nil {
			priceID = *p.StripePriceIDYearly
		} else if p.StripePriceIDMonthly != nil {
			priceID = *p.StripePriceIDMonthly
		}
	}
	if priceID == "" {
		return &p, "", fmt.Errorf("stripe price ID not configured for plan %s (%s)", p.Name, cycle)
	}
	return &p, priceID, nil
}

func (d *Deps) handleCreateCheckout(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.StripeSecretKey == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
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
		Plan          string `json:"plan"`
		Cycle         string `json:"cycle"`
		PriceID       string `json:"price_id"`
		ReturnTo      string `json:"return_to"`
		PromotionCode string `json:"promotion_code"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if body.Cycle == "" {
		body.Cycle = "monthly"
	}
	if body.Cycle != "monthly" && body.Cycle != "yearly" {
		httpx.WriteError(w, http.StatusBadRequest, "cycle must be 'monthly' or 'yearly'")
		return
	}
	promo, ok := billing.ValidatePromoCode(body.PromotionCode)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid promotion code format")
		return
	}

	// Duplicate live-subscription guard (409)
	existing, _ := d.queryOrgSubscription(r.Context(), orgID)
	if existing != nil && existing.StripeManaged && billing.IsLiveStatus(existing.Status) {
		httpx.WriteCodedError(w, http.StatusConflict, "SUBSCRIPTION_ALREADY_ACTIVE", "Organization already has an active Stripe subscription; use change-plan instead")
		return
	}

	plan, priceID, err := d.resolvePlanAndPrice(r.Context(), body.Plan, body.Cycle, body.PriceID)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Reuse existing Stripe customer or create a new one
	var customerID string
	if existing != nil && existing.StripeCustomerID != nil && *existing.StripeCustomerID != "" {
		customerID = *existing.StripeCustomerID
	} else {
		cust, err := customer.New(&stripe.CustomerParams{
			Email: stripe.String(user.Email),
			Name:  stripe.String(user.Name),
			Metadata: map[string]string{
				"organization_id": strconv.FormatInt(orgID, 10),
				"user_id":         strconv.FormatInt(user.ID, 10),
			},
		})
		if err != nil {
			httpx.WriteError(w, http.StatusBadGateway, "Failed to create Stripe customer")
			return
		}
		customerID = cust.ID
		_, _ = d.Pool.Exec(r.Context(), `
			UPDATE organization_subscriptions SET stripe_customer_id = $1, updated_at = NOW() WHERE organization_id = $2
		`, customerID, orgID)
	}

	returnPath := httpx.SafeRedirectPath(body.ReturnTo, "/settings/billing")
	successURL := appendQueryParams(d.Cfg.FrontendURL+returnPath, "success=true&session_id={CHECKOUT_SESSION_ID}")
	cancelURL := appendQueryParams(d.Cfg.FrontendURL+returnPath, "canceled=true")

	params := &stripe.CheckoutSessionParams{
		Customer:   stripe.String(customerID),
		Mode:       stripe.String(string(stripe.CheckoutSessionModeSubscription)),
		SuccessURL: stripe.String(successURL),
		CancelURL:  stripe.String(cancelURL),
		LineItems: []*stripe.CheckoutSessionLineItemParams{
			{Price: stripe.String(priceID), Quantity: stripe.Int64(1)},
		},
		Metadata: map[string]string{
			"organization_id": strconv.FormatInt(orgID, 10),
			"plan_name":       plan.Name,
			"billing_cycle":   body.Cycle,
		},
		SubscriptionData: &stripe.CheckoutSessionSubscriptionDataParams{
			Metadata: map[string]string{
				"organization_id": strconv.FormatInt(orgID, 10),
				"plan_name":       plan.Name,
				"billing_cycle":   body.Cycle,
			},
		},
	}

	if promo != "" {
		iter := promotioncode.List(&stripe.PromotionCodeListParams{
			Code:   stripe.String(promo),
			Active: stripe.Bool(true),
		})
		if iter.Next() {
			pc := iter.PromotionCode()
			params.Discounts = []*stripe.CheckoutSessionDiscountParams{
				{PromotionCode: stripe.String(pc.ID)},
			}
		} else {
			params.AllowPromotionCodes = stripe.Bool(true)
		}
	} else {
		params.AllowPromotionCodes = stripe.Bool(true)
	}

	sess, err := checkoutsession.New(params)
	if err != nil && len(params.Discounts) > 0 && billing.IsDiscountRejectionError(err) {
		params.Discounts = nil
		params.AllowPromotionCodes = stripe.Bool(true)
		sess, err = checkoutsession.New(params)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, "Failed to create Stripe checkout session")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"session_id":   sess.ID,
		"checkout_url": sess.URL,
	})
}

func (d *Deps) handleVerifyCheckout(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.StripeSecretKey == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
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
		SessionID string `json:"session_id"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || strings.TrimSpace(body.SessionID) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "session_id is required")
		return
	}

	sess, err := checkoutsession.Get(body.SessionID, &stripe.CheckoutSessionParams{
		Expand: []*string{stripe.String("subscription")},
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Could not retrieve checkout session")
		return
	}
	if sess.Metadata["organization_id"] != strconv.FormatInt(orgID, 10) {
		httpx.WriteError(w, http.StatusForbidden, "Checkout session does not belong to this organization")
		return
	}
	if sess.Status != stripe.CheckoutSessionStatusComplete {
		httpx.WriteError(w, http.StatusBadRequest, "Checkout session is not complete")
		return
	}
	if sess.Subscription != nil {
		d.syncStripeSubscription(r.Context(), orgID, sess.Subscription, sess.Metadata["plan_name"], sess.Metadata["billing_cycle"], time.Now().Unix())
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"plan":       sess.Metadata["plan_name"],
		"session_id": sess.ID,
	})
}

func (d *Deps) handlePreviewPlanChange(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.StripeSecretKey == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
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
		Plan  string `json:"plan"`
		Cycle string `json:"cycle"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.Plan == "" {
		httpx.WriteError(w, http.StatusBadRequest, "plan is required")
		return
	}
	if body.Cycle == "" {
		body.Cycle = "monthly"
	}

	sub, err := d.queryOrgSubscription(r.Context(), orgID)
	if err != nil || !sub.StripeManaged {
		httpx.WriteError(w, http.StatusBadRequest, "No active Stripe subscription to change")
		return
	}
	targetPlan, targetPriceID, err := d.resolvePlanAndPrice(r.Context(), body.Plan, body.Cycle, "")
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if strings.EqualFold(sub.Plan.Name, targetPlan.Name) && sub.BillingCycle == body.Cycle {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"change":             "same",
			"charge_today_cents": 0,
			"effective_at":       time.Now().UTC(),
		})
		return
	}

	curPrice := sub.Plan.PriceMonthlyUSD
	if sub.BillingCycle == "yearly" {
		curPrice = sub.Plan.PriceYearlyUSD
	}
	newPrice := targetPlan.PriceMonthlyUSD
	if body.Cycle == "yearly" {
		newPrice = targetPlan.PriceYearlyUSD
	}

	if newPrice < curPrice {
		effective := time.Now().UTC()
		if sub.CurrentPeriodEnd != nil {
			effective = *sub.CurrentPeriodEnd
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"change":             "downgrade",
			"charge_today_cents": 0,
			"effective_at":       effective,
		})
		return
	}

	stripeSub, err := subscription.Get(*sub.StripeSubscriptionID, nil)
	if err != nil || stripeSub.Items == nil || len(stripeSub.Items.Data) == 0 {
		httpx.WriteError(w, http.StatusBadGateway, "Failed to retrieve Stripe subscription")
		return
	}

	preview, err := invoice.CreatePreview(&stripe.InvoiceCreatePreviewParams{
		Customer:     sub.StripeCustomerID,
		Subscription: sub.StripeSubscriptionID,
		SubscriptionDetails: &stripe.InvoiceCreatePreviewSubscriptionDetailsParams{
			Items: []*stripe.InvoiceCreatePreviewSubscriptionDetailsItemParams{
				{ID: stripe.String(stripeSub.Items.Data[0].ID), Price: stripe.String(targetPriceID)},
			},
			ProrationBehavior: stripe.String("create_prorations"),
		},
	})
	chargeToday := int64(0)
	if err == nil && preview != nil {
		chargeToday = preview.AmountDue
	}
	changeType := "upgrade"
	if strings.EqualFold(sub.Plan.Name, targetPlan.Name) && body.Cycle == "yearly" {
		changeType = "interval_up"
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"change":             changeType,
		"charge_today_cents": chargeToday,
		"effective_at":       time.Now().UTC(),
	})
}

func (d *Deps) handleChangePlan(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.StripeSecretKey == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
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
		Plan  string `json:"plan"`
		Cycle string `json:"cycle"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil || body.Plan == "" {
		httpx.WriteError(w, http.StatusBadRequest, "plan is required")
		return
	}
	if body.Cycle == "" {
		body.Cycle = "monthly"
	}

	sub, err := d.queryOrgSubscription(r.Context(), orgID)
	if err != nil || !sub.StripeManaged {
		httpx.WriteError(w, http.StatusBadRequest, "No active Stripe subscription to change")
		return
	}
	targetPlan, targetPriceID, err := d.resolvePlanAndPrice(r.Context(), body.Plan, body.Cycle, "")
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.EqualFold(sub.Plan.Name, targetPlan.Name) && sub.BillingCycle == body.Cycle {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"result":  "same",
			"plan":    targetPlan.Name,
			"cycle":   body.Cycle,
		})
		return
	}

	curPrice := sub.Plan.PriceMonthlyUSD
	if sub.BillingCycle == "yearly" {
		curPrice = sub.Plan.PriceYearlyUSD
	}
	newPrice := targetPlan.PriceMonthlyUSD
	if body.Cycle == "yearly" {
		newPrice = targetPlan.PriceYearlyUSD
	}

	if newPrice < curPrice {
		// Schedule downgrade at period end
		_, err = d.Pool.Exec(r.Context(), `
			UPDATE organization_subscriptions
			SET scheduled_plan_name = $1, scheduled_billing_cycle = $2, scheduled_change_at = current_period_end, updated_at = NOW()
			WHERE organization_id = $3
		`, targetPlan.Name, body.Cycle, orgID)
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "Failed to schedule downgrade")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"success":             true,
			"result":              "scheduled",
			"plan":                targetPlan.Name,
			"cycle":               body.Cycle,
			"scheduled_change_at": sub.CurrentPeriodEnd,
		})
		return
	}

	stripeSub, err := subscription.Get(*sub.StripeSubscriptionID, nil)
	if err != nil || stripeSub.Items == nil || len(stripeSub.Items.Data) == 0 {
		httpx.WriteError(w, http.StatusBadGateway, "Failed to retrieve Stripe subscription")
		return
	}
	updated, err := subscription.Update(*sub.StripeSubscriptionID, &stripe.SubscriptionParams{
		CancelAtPeriodEnd: stripe.Bool(false),
		ProrationBehavior: stripe.String("create_prorations"),
		Items: []*stripe.SubscriptionItemsParams{
			{ID: stripe.String(stripeSub.Items.Data[0].ID), Price: stripe.String(targetPriceID)},
		},
		Metadata: map[string]string{
			"organization_id": strconv.FormatInt(orgID, 10),
			"plan_name":       targetPlan.Name,
			"billing_cycle":   body.Cycle,
		},
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, "Failed to update Stripe subscription")
		return
	}
	d.syncStripeSubscription(r.Context(), orgID, updated, targetPlan.Name, body.Cycle, time.Now().Unix())
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"result":  "changed",
		"plan":    targetPlan.Name,
		"cycle":   body.Cycle,
	})
}

func (d *Deps) handleCreateBillingPortal(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.StripeSecretKey == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe is not configured")
		return
	}
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	sub, err := d.queryOrgSubscription(r.Context(), orgID)
	if err != nil || sub.StripeCustomerID == nil || *sub.StripeCustomerID == "" {
		httpx.WriteError(w, http.StatusBadRequest, "No Stripe billing profile found for this organization")
		return
	}
	returnURL := d.Cfg.FrontendURL + "/settings/billing"
	if raw := r.URL.Query().Get("return_url"); isSameOriginURL(raw, d.Cfg.FrontendURL) {
		returnURL = raw
	}
	sess, err := billingportal.New(&stripe.BillingPortalSessionParams{
		Customer:  sub.StripeCustomerID,
		ReturnURL: stripe.String(returnURL),
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, "Failed to create Stripe portal session")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"portal_url": sess.URL})
}

func (d *Deps) handleCancelSubscription(w http.ResponseWriter, r *http.Request) {
	user := middleware.UserFromContext(r.Context())
	orgID, err := strconv.ParseInt(chi.URLParam(r, "organizationId"), 10, 64)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid organization ID")
		return
	}
	role, err := d.getOrgMemberRole(r.Context(), orgID, user.ID)
	if err != nil || !canManageOrg(role, user) {
		httpx.WriteError(w, http.StatusForbidden, "Owner or admin role required")
		return
	}
	sub, err := d.queryOrgSubscription(r.Context(), orgID)
	if err != nil || !sub.StripeManaged {
		httpx.WriteError(w, http.StatusBadRequest, "No Stripe-managed subscription to cancel")
		return
	}
	if d.Cfg.StripeSecretKey == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe is not configured")
		return
	}
	immediately := strings.EqualFold(r.URL.Query().Get("immediately"), "true")
	if immediately {
		if _, err := subscription.Cancel(*sub.StripeSubscriptionID, nil); err != nil {
			httpx.WriteError(w, http.StatusBadGateway, "Failed to cancel subscription")
			return
		}
		_, _ = d.Pool.Exec(r.Context(), `
			UPDATE organization_subscriptions SET status = 'canceled', canceled_at = NOW(), cancel_at_period_end = FALSE, updated_at = NOW()
			WHERE organization_id = $1
		`, orgID)
	} else {
		if _, err := subscription.Update(*sub.StripeSubscriptionID, &stripe.SubscriptionParams{
			CancelAtPeriodEnd: stripe.Bool(true),
		}); err != nil {
			httpx.WriteError(w, http.StatusBadGateway, "Failed to schedule cancellation")
			return
		}
		_, _ = d.Pool.Exec(r.Context(), `
			UPDATE organization_subscriptions SET cancel_at_period_end = TRUE, updated_at = NOW()
			WHERE organization_id = $1
		`, orgID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

// handleStripeWebhook verifies Stripe-Signature, atomically deduplicates events,
// replays failed events, and returns HTTP 500 on handler failure so Stripe retries.
func (d *Deps) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	if d.Cfg.StripeWebhookSecret == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "Stripe webhook secret not configured")
		return
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Failed to read webhook body")
		return
	}
	sigHeader := r.Header.Get("Stripe-Signature")
	event, err := webhook.ConstructEventWithOptions(payload, sigHeader, d.Cfg.StripeWebhookSecret, webhook.ConstructEventOptions{
		IgnoreAPIVersionMismatch: true,
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "Invalid Stripe signature")
		return
	}

	// Atomic deduplication: insert new event or reclaim if previously failed
	var claimed string
	err = d.Pool.QueryRow(r.Context(), `
		INSERT INTO stripe_webhook_events (event_id, event_type, status)
		VALUES ($1, $2, 'processing')
		ON CONFLICT (event_id) DO UPDATE
			SET status = 'processing', error_message = NULL
			WHERE stripe_webhook_events.status = 'failed'
		RETURNING event_id
	`, event.ID, string(event.Type)).Scan(&claimed)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Already processed or currently processing -> ack 200 idempotently
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"received": true, "duplicate": true})
			return
		}
		slog.Error("stripe.webhook_dedup_db_error", "event_id", event.ID, "err", err)
		httpx.WriteError(w, http.StatusInternalServerError, "Failed to record webhook event")
		return
	}

	if err := d.dispatchStripeEvent(r.Context(), event); err != nil {
		slog.Error("stripe.webhook_failed", "event_id", event.ID, "type", event.Type, "err", err)
		_, _ = d.Pool.Exec(r.Context(), `
			UPDATE stripe_webhook_events SET status = 'failed', error_message = $1 WHERE event_id = $2
		`, err.Error(), event.ID)
		httpx.WriteError(w, http.StatusInternalServerError, "Webhook handler failed")
		return
	}

	_, _ = d.Pool.Exec(r.Context(), `
		UPDATE stripe_webhook_events SET status = 'processed', processed_at = NOW() WHERE event_id = $1
	`, event.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"received": true})
}

func (d *Deps) dispatchStripeEvent(ctx context.Context, event stripe.Event) error {
	switch event.Type {
	case "checkout.session.completed":
		var sess stripe.CheckoutSession
		if err := json.Unmarshal(event.Data.Raw, &sess); err != nil {
			return err
		}
		orgID, _ := strconv.ParseInt(sess.Metadata["organization_id"], 10, 64)
		if orgID > 0 && sess.Subscription != nil && sess.Subscription.ID != "" {
			if sub, err := subscription.Get(sess.Subscription.ID, nil); err == nil {
				d.syncStripeSubscription(ctx, orgID, sub, sess.Metadata["plan_name"], sess.Metadata["billing_cycle"], event.Created)
			}
		}
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
		var sub stripe.Subscription
		if err := json.Unmarshal(event.Data.Raw, &sub); err != nil {
			return err
		}
		orgID, _ := strconv.ParseInt(sub.Metadata["organization_id"], 10, 64)
		if orgID == 0 {
			_ = d.Pool.QueryRow(ctx, `SELECT organization_id FROM organization_subscriptions WHERE stripe_subscription_id = $1`, sub.ID).Scan(&orgID)
		}
		if orgID > 0 {
			d.syncStripeSubscription(ctx, orgID, &sub, sub.Metadata["plan_name"], sub.Metadata["billing_cycle"], event.Created)
		}
	case "invoice.payment_succeeded", "invoice.paid":
		var inv stripe.Invoice
		if err := json.Unmarshal(event.Data.Raw, &inv); err != nil {
			return err
		}
		subStripeID := billing.ExtractInvoiceSubscriptionID(&inv, event.Data.Raw)
		if subStripeID != "" {
			var subRowID int64
			if err := d.Pool.QueryRow(ctx, `SELECT id FROM organization_subscriptions WHERE stripe_subscription_id = $1`, subStripeID).Scan(&subRowID); err == nil {
				paidAt := billing.ExtractInvoicePaidAt(&inv)
				_, err = d.Pool.Exec(ctx, `
					INSERT INTO billing_history (subscription_id, stripe_invoice_id, amount, currency, status, invoice_date, paid_at, invoice_url, invoice_pdf, description)
					VALUES ($1, $2, $3, $4, 'paid', $5, $6, $7, $8, $9)
					ON CONFLICT (stripe_invoice_id) DO UPDATE
					SET status = 'paid', paid_at = COALESCE(EXCLUDED.paid_at, billing_history.paid_at),
					    invoice_url = COALESCE(EXCLUDED.invoice_url, billing_history.invoice_url),
					    invoice_pdf = COALESCE(EXCLUDED.invoice_pdf, billing_history.invoice_pdf)
				`, subRowID, inv.ID, inv.AmountPaid, string(inv.Currency), time.Unix(inv.Created, 0).UTC(), paidAt, inv.HostedInvoiceURL, inv.InvoicePDF, inv.Description)
				return err
			}
		}
	case "invoice.payment_failed":
		var inv stripe.Invoice
		if err := json.Unmarshal(event.Data.Raw, &inv); err != nil {
			return err
		}
		if subStripeID := billing.ExtractInvoiceSubscriptionID(&inv, event.Data.Raw); subStripeID != "" {
			_, _ = d.Pool.Exec(ctx, `UPDATE organization_subscriptions SET status = 'past_due', updated_at = NOW() WHERE stripe_subscription_id = $1`, subStripeID)
		}
	case "charge.refunded":
		var ch stripe.Charge
		if err := json.Unmarshal(event.Data.Raw, &ch); err != nil {
			return err
		}
		if ch.PaymentIntent != nil && ch.PaymentIntent.ID != "" {
			_, _ = d.Pool.Exec(ctx, `UPDATE billing_history SET status = 'refunded' WHERE stripe_payment_intent_id = $1`, ch.PaymentIntent.ID)
		}
	case "charge.dispute.created", "charge.dispute.closed":
		slog.Warn("stripe.dispute_event", "event_id", event.ID, "type", event.Type)
	}
	return nil
}

func (d *Deps) syncStripeSubscription(ctx context.Context, orgID int64, sub *stripe.Subscription, planName, cycle string, eventCreated int64) {
	if sub == nil {
		return
	}
	// Monotonicity guard: ignore out-of-order older Stripe events
	var lastCreated *int64
	_ = d.Pool.QueryRow(ctx, `SELECT last_stripe_event_created_at FROM organization_subscriptions WHERE organization_id = $1`, orgID).Scan(&lastCreated)
	if lastCreated != nil && eventCreated > 0 && eventCreated < *lastCreated {
		return
	}

	var planID int64
	if planName != "" {
		_ = d.Pool.QueryRow(ctx, `SELECT id FROM subscription_plans WHERE LOWER(name) = LOWER($1)`, planName).Scan(&planID)
	}
	if planID == 0 {
		_ = d.Pool.QueryRow(ctx, `SELECT id FROM subscription_plans WHERE name = 'free' LIMIT 1`).Scan(&planID)
	}
	if cycle == "" {
		cycle = "monthly"
	}

	periodStart, periodEnd := billing.ExtractSubscriptionPeriod(sub)
	var trialStart, trialEnd *time.Time
	if sub.TrialStart > 0 {
		t := time.Unix(sub.TrialStart, 0).UTC()
		trialStart = &t
	}
	if sub.TrialEnd > 0 {
		t := time.Unix(sub.TrialEnd, 0).UTC()
		trialEnd = &t
	}
	var custID string
	if sub.Customer != nil {
		custID = sub.Customer.ID
	}

	_, _ = d.Pool.Exec(ctx, `
		INSERT INTO organization_subscriptions
			(organization_id, plan_id, stripe_customer_id, stripe_subscription_id, status, billing_cycle,
			 current_period_start, current_period_end, cancel_at_period_end, trial_start, trial_end, last_stripe_event_created_at)
		VALUES ($1, $2, NULLIF($3,''), $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (organization_id) DO UPDATE SET
			plan_id = CASE WHEN EXCLUDED.plan_id > 0 THEN EXCLUDED.plan_id ELSE organization_subscriptions.plan_id END,
			stripe_customer_id = COALESCE(EXCLUDED.stripe_customer_id, organization_subscriptions.stripe_customer_id),
			stripe_subscription_id = EXCLUDED.stripe_subscription_id,
			status = EXCLUDED.status,
			billing_cycle = EXCLUDED.billing_cycle,
			current_period_start = COALESCE(EXCLUDED.current_period_start, organization_subscriptions.current_period_start),
			current_period_end = COALESCE(EXCLUDED.current_period_end, organization_subscriptions.current_period_end),
			cancel_at_period_end = EXCLUDED.cancel_at_period_end,
			trial_start = EXCLUDED.trial_start,
			trial_end = EXCLUDED.trial_end,
			last_stripe_event_created_at = GREATEST(COALESCE(organization_subscriptions.last_stripe_event_created_at, 0), EXCLUDED.last_stripe_event_created_at),
			scheduled_plan_name = NULL,
			scheduled_billing_cycle = NULL,
			scheduled_change_at = NULL,
			updated_at = NOW()
	`, orgID, planID, custID, sub.ID, string(sub.Status), cycle, periodStart, periodEnd, sub.CancelAtPeriodEnd, trialStart, trialEnd, eventCreated)

	if planName != "" && billing.IsEntitledStatus(string(sub.Status)) {
		_, _ = d.Pool.Exec(ctx, `UPDATE organizations SET plan = $1, updated_at = NOW() WHERE id = $2`, planName, orgID)
	} else if sub.Status == stripe.SubscriptionStatusCanceled {
		_, _ = d.Pool.Exec(ctx, `UPDATE organizations SET plan = 'free', updated_at = NOW() WHERE id = $1`, orgID)
	}
}

func isSameOriginURL(raw, base string) bool {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(base) == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return false
	}
	b, err := url.Parse(base)
	if err != nil || b.Scheme == "" || b.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, b.Scheme) && strings.EqualFold(u.Host, b.Host)
}

func appendQueryParams(rawURL, extraQuery string) string {
	if strings.Contains(rawURL, "?") {
		return rawURL + "&" + extraQuery
	}
	return rawURL + "?" + extraQuery
}
