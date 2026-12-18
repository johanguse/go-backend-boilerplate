package models

import (
	"encoding/json"
	"time"
)

// User represents a platform account compatible with both FastAPI and Better Auth frontends.
type User struct {
	ID                  int64     `json:"id"`
	Email               string    `json:"email"`
	PasswordHash        *string   `json:"-"`
	Name                string    `json:"name"`
	Role                string    `json:"role"`
	Status              string    `json:"status"`
	IsActive            bool      `json:"is_active"`
	IsVerified          bool      `json:"is_verified"`
	EmailVerified       bool      `json:"emailVerified"`
	IsSuperuser         bool      `json:"is_superuser"`
	Image               *string   `json:"image,omitempty"`
	OnboardingCompleted bool      `json:"onboarding_completed"`
	OnboardingStep      int       `json:"onboarding_step"`
	PushToken           *string   `json:"push_token,omitempty"`
	Company             *string   `json:"company,omitempty"`
	JobTitle            *string   `json:"job_title,omitempty"`
	Country             *string   `json:"country,omitempty"`
	Phone               *string   `json:"phone,omitempty"`
	Bio                 *string   `json:"bio,omitempty"`
	Website             *string   `json:"website,omitempty"`
	TaxID               *string   `json:"tax_id,omitempty"`
	CompanyName         *string   `json:"company_name,omitempty"`
	AddressStreet       *string   `json:"address_street,omitempty"`
	AddressCity         *string   `json:"address_city,omitempty"`
	AddressState        *string   `json:"address_state,omitempty"`
	AddressPostalCode   *string   `json:"address_postal_code,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// Organization represents a multi-tenant workspace.
type Organization struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Slug        string         `json:"slug"`
	Logo        *string        `json:"logo,omitempty"`
	Description *string        `json:"description,omitempty"`
	Plan        string         `json:"plan"`
	OwnerID     int64          `json:"owner_id"`
	MyRole      string         `json:"my_role,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// OrganizationMember represents a user's membership in an organization.
type OrganizationMember struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	UserID         int64     `json:"user_id"`
	Role           string    `json:"role"`
	Email          string    `json:"email,omitempty"`
	Name           string    `json:"name,omitempty"`
	Image          *string   `json:"image,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Team represents a sub-group within an organization.
type Team struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	Name           string    `json:"name"`
	Slug           string    `json:"slug"`
	Description    *string   `json:"description,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// TeamMember represents a user belonging to a team.
type TeamMember struct {
	ID        int64     `json:"id"`
	TeamID    int64     `json:"team_id"`
	UserID    int64     `json:"user_id"`
	Role      string    `json:"role"`
	Email     string    `json:"email,omitempty"`
	Name      string    `json:"name,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Invitation represents a pending or resolved organization invite.
type Invitation struct {
	ID               int64     `json:"id"`
	OrganizationID   int64     `json:"organization_id"`
	OrganizationName string    `json:"organization_name,omitempty"`
	InviterID        int64     `json:"inviter_id"`
	Email            string    `json:"email"`
	Role             string    `json:"role"`
	Token            string    `json:"token,omitempty"`
	Status           string    `json:"status"`
	ExpiresAt        time.Time `json:"expires_at"`
	CreatedAt        time.Time `json:"created_at"`
}

// Project belongs to an organization.
type Project struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	CreatedBy      *int64    `json:"created_by,omitempty"`
	Name           string    `json:"name"`
	Description    *string   `json:"description,omitempty"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SubscriptionPlan describes a billable tier.
type SubscriptionPlan struct {
	ID                   int64           `json:"id"`
	Name                 string          `json:"name"`
	DisplayName          string          `json:"display_name"`
	Description          *string         `json:"description,omitempty"`
	PriceMonthlyUSD      int             `json:"price_monthly_usd"`
	PriceYearlyUSD       int             `json:"price_yearly_usd"`
	PriceMonthlyEUR      *int            `json:"price_monthly_eur,omitempty"`
	PriceYearlyEUR       *int            `json:"price_yearly_eur,omitempty"`
	PriceMonthlyGBP      *int            `json:"price_monthly_gbp,omitempty"`
	PriceYearlyGBP       *int            `json:"price_yearly_gbp,omitempty"`
	PriceMonthlyBRL      *int            `json:"price_monthly_brl,omitempty"`
	PriceYearlyBRL       *int            `json:"price_yearly_brl,omitempty"`
	StripePriceIDMonthly *string         `json:"stripe_price_id_monthly,omitempty"`
	StripePriceIDYearly  *string         `json:"stripe_price_id_yearly,omitempty"`
	MaxProjects          int             `json:"max_projects"`
	MaxUsers             int             `json:"max_users"`
	MaxStorageGB         int             `json:"max_storage_gb"`
	Features             json.RawMessage `json:"features"`
	IsPopular            bool            `json:"is_popular"`
	IsActive             bool            `json:"is_active"`
}

// OrganizationSubscription tracks an org's Stripe or manual plan state.
type OrganizationSubscription struct {
	ID                     int64             `json:"id"`
	OrganizationID         int64             `json:"organization_id"`
	PlanID                 int64             `json:"plan_id"`
	StripeCustomerID       *string           `json:"stripe_customer_id,omitempty"`
	StripeSubscriptionID   *string           `json:"stripe_subscription_id,omitempty"`
	StripeManaged          bool              `json:"stripe_managed"`
	Status                 string            `json:"status"`
	BillingCycle           string            `json:"billing_cycle"`
	CurrentPeriodStart     *time.Time        `json:"current_period_start,omitempty"`
	CurrentPeriodEnd       *time.Time        `json:"current_period_end,omitempty"`
	CancelAtPeriodEnd      bool              `json:"cancel_at_period_end"`
	CanceledAt             *time.Time        `json:"canceled_at,omitempty"`
	TrialStart             *time.Time        `json:"trial_start,omitempty"`
	TrialEnd               *time.Time        `json:"trial_end,omitempty"`
	ScheduledPlanName      *string           `json:"scheduled_plan_name,omitempty"`
	ScheduledBillingCycle  *string           `json:"scheduled_billing_cycle,omitempty"`
	ScheduledChangeAt      *time.Time        `json:"scheduled_change_at,omitempty"`
	LastStripeEventCreated *int64            `json:"-"`
	CurrentUsersCount      int               `json:"current_users_count"`
	CurrentProjectsCount   int               `json:"current_projects_count"`
	CurrentStorageGB       int               `json:"current_storage_gb"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
	Plan                   *SubscriptionPlan `json:"plan,omitempty"`
}

// BillingHistoryItem records a Stripe invoice/payment event.
type BillingHistoryItem struct {
	ID                    int64      `json:"id"`
	SubscriptionID        int64      `json:"subscription_id"`
	StripeInvoiceID       *string    `json:"stripe_invoice_id,omitempty"`
	StripePaymentIntentID *string    `json:"stripe_payment_intent_id,omitempty"`
	Amount                int        `json:"amount"`
	Currency              string     `json:"currency"`
	Status                string     `json:"status"`
	InvoiceDate           time.Time  `json:"invoice_date"`
	PaidAt                *time.Time `json:"paid_at,omitempty"`
	InvoiceURL            *string    `json:"invoice_url,omitempty"`
	InvoicePDF            *string    `json:"invoice_pdf,omitempty"`
	Description           *string    `json:"description,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
}

// ActivityLog captures auditable user/org events for admin visibility.
type ActivityLog struct {
	ID             int64           `json:"id"`
	UserID         *int64          `json:"user_id,omitempty"`
	OrganizationID *int64          `json:"organization_id,omitempty"`
	ActionType     string          `json:"action_type"`
	ResourceType   *string         `json:"resource_type,omitempty"`
	ResourceID     *string         `json:"resource_id,omitempty"`
	Description    *string         `json:"description,omitempty"`
	IPAddress      *string         `json:"ip_address,omitempty"`
	UserAgent      *string         `json:"user_agent,omitempty"`
	Metadata       json.RawMessage `json:"metadata"`
	CreatedAt      time.Time       `json:"created_at"`
}

// AIContentTemplate stores reusable prompt templates for an organization.
type AIContentTemplate struct {
	ID             int64           `json:"id"`
	OrganizationID int64           `json:"organization_id"`
	UserID         int64           `json:"user_id"`
	Name           string          `json:"name"`
	TemplateType   string          `json:"template_type"`
	PromptTemplate string          `json:"prompt_template"`
	Settings       json.RawMessage `json:"settings"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// AIContentGeneration stores generated content records.
type AIContentGeneration struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	UserID         int64     `json:"user_id"`
	TemplateID     *int64    `json:"template_id,omitempty"`
	Prompt         string    `json:"prompt"`
	Output         string    `json:"output"`
	Model          string    `json:"model"`
	TokensUsed     int       `json:"tokens_used"`
	CreatedAt      time.Time `json:"created_at"`
}

// AIAnalyticsQuery stores natural-language analytics queries & responses.
type AIAnalyticsQuery struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	UserID         int64     `json:"user_id"`
	Question       string    `json:"question"`
	Answer         string    `json:"answer"`
	Model          string    `json:"model"`
	TokensUsed     int       `json:"tokens_used"`
	CreatedAt      time.Time `json:"created_at"`
}

// FiscalTaxInfo stores Brazilian tax details for NFS-e issuance.
type FiscalTaxInfo struct {
	ID                  int64     `json:"id"`
	UserID              int64     `json:"user_id"`
	CPFCNPJ             string    `json:"cpf_cnpj"`
	FullName            string    `json:"full_name"`
	Email               string    `json:"email"`
	Phone               *string   `json:"phone,omitempty"`
	AddressStreet       string    `json:"address_street"`
	AddressNumber       string    `json:"address_number"`
	AddressComplement   *string   `json:"address_complement,omitempty"`
	AddressNeighborhood string    `json:"address_neighborhood"`
	AddressCity         string    `json:"address_city"`
	AddressCityCode     *string   `json:"address_city_code,omitempty"`
	AddressState        string    `json:"address_state"`
	AddressPostalCode   string    `json:"address_postal_code"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// FiscalNFSeInvoice tracks Brazilian service invoices (NFS-e).
type FiscalNFSeInvoice struct {
	ID          int64      `json:"id"`
	UserID      int64      `json:"user_id"`
	ExternalID  *string    `json:"external_id,omitempty"`
	Status      string     `json:"status"`
	AmountCents int        `json:"amount_cents"`
	Description *string    `json:"description,omitempty"`
	PDFURL      *string    `json:"pdf_url,omitempty"`
	XMLURL      *string    `json:"xml_url,omitempty"`
	IssuedAt    *time.Time `json:"issued_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}
