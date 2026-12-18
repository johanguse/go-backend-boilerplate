# Go SaaS Boilerplate Backend (`Chi + Huma v2 + pgx/v5`)

Production-ready Go backend with full API contract parity across `fastapi-boilerplate-frontend`, `fastapi-boilerplate-backend`, and `bun-hono-backend-boiplerplate`.

## Stack
- **HTTP Router & OpenAPI 3.1**: [chi/v5](https://github.com/go-chi/chi) + [Huma v2](https://huma.rocks) (automatic `/openapi.json` + Scalar UI at `/docs`)
- **Database**: [pgx/v5](https://github.com/jackc/pgx) connection pool + embedded [goose/v3](https://github.com/pressly/goose) SQL migrations
- **Payments**: Official [stripe-go/v82](https://github.com/stripe/stripe-go) with Basil/Clover period/invoice helpers, atomic webhook deduplication, failed-event replay, monotonicity guard, promo code fallback, `verify-checkout`, and `change-plan/preview` + `change-plan`
- **AI & MCP**: Official [openai-go](https://github.com/openai/openai-go) (works with OpenAI, OpenRouter, Ollama, Groq, DeepSeek via `AI_BASE_URL`) + SSE streaming chat, AI Content, AI Analytics, and a built-in read-only **Model Context Protocol (MCP)** endpoint at `POST /mcp`
- **Storage & Email**: Cloudflare R2 / S3 (`aws-sdk-go-v2`) + Cloudflare Email Service over SMTP (stdlib `net/smtp`, implicit TLS; dev preview logging fallback)

## Quick Start

```bash
cp .env.example .env
# Edit DATABASE_URL and optional keys in .env
make dev
```

- API Root: `http://localhost:8000/`
- Interactive Docs (Scalar): `http://localhost:8000/docs`
- OpenAPI 3.1 Spec: `http://localhost:8000/openapi.json`
- MCP Endpoint: `POST http://localhost:8000/mcp`

## Commands

```bash
make dev            # Run API server locally
make build          # Build binary to bin/server
make fmt            # Format code with vxc fmt (gofumpt + goimports)
make lint           # Lint with vxc lint (syntax + govet + staticcheck)
make test           # Run go test -race -v ./...
make test-affected  # Run vxc test on changed packages only
make check          # Run fmt-check + lint + vet + test
make migrate        # Run embedded goose SQL migrations and exit
```

## Included Feature Modules
- **Security**: `CSRFOrigin` middleware (cookie-protected unsafe methods), Cloudflare Turnstile (`GET /api/v1/auth/turnstile` + fail-closed middleware), HMAC-signed OAuth state, `SafeRedirectPath`, non-enumerating password-reset & verification flows
- **Auth & Users**: Email/password, Better Auth session cookies + Bearer JWT, passwordless 6-digit OTP, Google/GitHub OAuth + account unlink guard, profile & onboarding routes
- **Organizations, Teams & Invitations**: Multi-tenant workspaces with `metadata.role` parity, org members/roles, nested teams & team members, token-based invitations, JSON/CSV exports
- **Projects & Admin**: Project CRUD + exports, admin user management, platform stats, growth/revenue analytics charts, and `activity_logs`
- **Subscriptions & Webhooks**: Plans catalog, Checkout (409 duplicate-sub guard, customer reuse, promo fallback), `verify-checkout`, prorated plan upgrades & scheduled downgrades, Customer Portal, cancellation, usage metrics, billing history, and idempotent Stripe webhooks
- **Optional Brazilian Fiscal (`FISCAL_ENABLED=true`)**: CPF/CNPJ mod-11 validator, 27 Brazilian states, tax-info CRUD, NFS-e listing, and HMAC webhook
- **AI & MCP**: SSE streaming `/api/v1/chat/stream`, `/api/v1/ai-content/*`, `/api/v1/ai-analytics/*`, `/api/v1/ai-usage/dashboard`, and JSON-RPC 2.0 `POST /mcp`
