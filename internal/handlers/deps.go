package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/johanguse/go-backend-boilerplate/internal/config"
	"github.com/johanguse/go-backend-boilerplate/internal/middleware"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
	"github.com/johanguse/go-backend-boilerplate/internal/services"
)

// Deps bundles shared dependencies injected into all domain HTTP handlers.
type Deps struct {
	Cfg       *config.Config
	Pool      *pgxpool.Pool
	Auth      *middleware.AuthMiddleware
	Turnstile *middleware.TurnstileVerifier
	Email     *services.EmailService
	Activity  *services.ActivityService
	Storage   *services.StorageService
	AI        *services.AIService
}

const userSelectCols = `
	id, email, password_hash, name, role, status, is_active, is_verified, is_superuser,
	image, onboarding_completed, onboarding_step, push_token, company, job_title,
	country, phone, bio, website, tax_id, company_name, address_street,
	address_city, address_state, address_postal_code, created_at, updated_at
`

func scanUser(row pgx.Row) (*models.User, error) {
	var u models.User
	err := row.Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.Name, &u.Role, &u.Status,
		&u.IsActive, &u.IsVerified, &u.IsSuperuser, &u.Image,
		&u.OnboardingCompleted, &u.OnboardingStep, &u.PushToken,
		&u.Company, &u.JobTitle, &u.Country, &u.Phone, &u.Bio, &u.Website,
		&u.TaxID, &u.CompanyName, &u.AddressStreet, &u.AddressCity,
		&u.AddressState, &u.AddressPostalCode, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	u.EmailVerified = u.IsVerified
	return &u, nil
}

// LoadUserByID fetches a user by primary key.
func LoadUserByID(pool *pgxpool.Pool) middleware.UserLoader {
	return func(ctx context.Context, userID int64) (*models.User, error) {
		if pool == nil {
			return nil, pgx.ErrNoRows
		}
		return scanUser(pool.QueryRow(ctx, `SELECT `+userSelectCols+` FROM users WHERE id = $1`, userID))
	}
}

func (d *Deps) loadUserByEmail(ctx context.Context, email string) (*models.User, error) {
	return scanUser(d.Pool.QueryRow(ctx, `SELECT `+userSelectCols+` FROM users WHERE LOWER(email) = LOWER($1)`, email))
}

func (d *Deps) setSessionCookie(w http.ResponseWriter, token string) {
	sameSite := http.SameSiteLaxMode
	if d.Cfg.IsProduction() {
		sameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     d.Cfg.SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   d.Cfg.JWTLifetimeSeconds,
		HttpOnly: true,
		Secure:   d.Cfg.IsProduction(),
		SameSite: sameSite,
	})
}

func (d *Deps) clearSessionCookie(w http.ResponseWriter) {
	sameSite := http.SameSiteLaxMode
	if d.Cfg.IsProduction() {
		sameSite = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{
		Name:     d.Cfg.SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   d.Cfg.IsProduction(),
		SameSite: sameSite,
	})
}

func (d *Deps) getOrgMemberRole(ctx context.Context, orgID, userID int64) (string, error) {
	var role string
	err := d.Pool.QueryRow(ctx, `
		SELECT role FROM organization_members WHERE organization_id = $1 AND user_id = $2
	`, orgID, userID).Scan(&role)
	return role, err
}

func canManageOrg(role string, u *models.User) bool {
	if u != nil && (u.IsSuperuser || u.Role == "admin") {
		return true
	}
	return role == "owner" || role == "admin"
}

func (d *Deps) canManageOrgUser(ctx context.Context, orgID int64, u *models.User) (string, bool) {
	if u == nil {
		return "", false
	}
	role, err := d.getOrgMemberRole(ctx, orgID, u.ID)
	if u.IsSuperuser || u.Role == "admin" {
		return role, true
	}
	if err != nil {
		return "", false
	}
	return role, canManageOrg(role, u)
}
