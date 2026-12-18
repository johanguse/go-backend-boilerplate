package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
	"github.com/johanguse/go-backend-boilerplate/internal/models"
)

type ctxKey string

const userCtxKey ctxKey = "auth_user"

// UserLoader resolves a user ID to a full User record.
type UserLoader func(ctx context.Context, userID int64) (*models.User, error)

// UserFromContext returns the authenticated user stored in ctx, or nil.
func UserFromContext(ctx context.Context) *models.User {
	u, _ := ctx.Value(userCtxKey).(*models.User)
	return u
}

// ContextWithUser attaches a user to ctx (also handy for tests).
func ContextWithUser(ctx context.Context, u *models.User) context.Context {
	return context.WithValue(ctx, userCtxKey, u)
}

// ExtractToken retrieves a JWT from Authorization Bearer header or session cookie.
func ExtractToken(r *http.Request, cookieName string) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if cookieName != "" {
		if c, err := r.Cookie(cookieName); err == nil && strings.TrimSpace(c.Value) != "" {
			return strings.TrimSpace(c.Value)
		}
	}
	if c, err := r.Cookie("access_token"); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

// AuthMiddleware builds RequireAuth and OptionalAuth middleware backed by JWT + UserLoader.
type AuthMiddleware struct {
	JWTSecret  string
	CookieName string
	LoadUser   UserLoader
}

// Optional loads the authenticated user into context if a valid token is present.
func (a *AuthMiddleware) Optional(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ExtractToken(r, a.CookieName)
		if token != "" {
			if claims, err := httpx.VerifyJWT(a.JWTSecret, token); err == nil && claims.UserID > 0 {
				if user, err := a.LoadUser(r.Context(), claims.UserID); err == nil && user != nil && user.IsActive {
					r = r.WithContext(ContextWithUser(r.Context(), user))
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Require enforces authentication and rejects unauthenticated requests with 401.
func (a *AuthMiddleware) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFromContext(r.Context()) != nil {
			next.ServeHTTP(w, r)
			return
		}
		token := ExtractToken(r, a.CookieName)
		if token == "" {
			httpx.WriteError(w, http.StatusUnauthorized, "Authentication required")
			return
		}
		claims, err := httpx.VerifyJWT(a.JWTSecret, token)
		if err != nil || claims.UserID <= 0 {
			httpx.WriteError(w, http.StatusUnauthorized, "Invalid or expired token")
			return
		}
		user, err := a.LoadUser(r.Context(), claims.UserID)
		if err != nil || user == nil || !user.IsActive {
			httpx.WriteError(w, http.StatusUnauthorized, "User not found or inactive")
			return
		}
		next.ServeHTTP(w, r.WithContext(ContextWithUser(r.Context(), user)))
	})
}

// RequireAdmin enforces admin or superuser privileges on top of Require.
func (a *AuthMiddleware) RequireAdmin(next http.Handler) http.Handler {
	return a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if user == nil || (!user.IsSuperuser && !strings.EqualFold(user.Role, "admin")) {
			httpx.WriteError(w, http.StatusForbidden, "Admin access required")
			return
		}
		next.ServeHTTP(w, r)
	}))
}
