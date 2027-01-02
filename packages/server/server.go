package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/google/uuid"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/handler"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
	"golang.org/x/time/rate"
	"gorm.io/gorm"
)

func New(cfg *config.Config, db *gorm.DB) *http.Server {
	r := chi.NewRouter()

	allowedOrigins := []string{cfg.FrontendURL}
	// Always allow local dev origins so `go run` works without extra config.
	if cfg.FrontendURL != "http://localhost:5173" {
		allowedOrigins = append(allowedOrigins, "http://localhost:5173", "http://localhost:4173")
	}
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   allowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		AllowCredentials: false,
		MaxAge:           300,
	}))
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)
	r.Use(chimiddleware.RequestID)
	// Build services first so the org-member middleware can reference them.
	svc := service.New(db, cfg)

	// Extension middleware, pre-auth phase. Empty in CE builds - the caller is
	// not yet known here, so this is for transport concerns only.
	for _, mw := range middlewareFor(0, PriorityBeforeAuth) {
		r.Use(mw)
	}

	// 20 invalid agent-token attempts per minute per IP (defence-in-depth).
	agentFailLimiter := middleware.NewIPRateLimiter(rate.Every(3*time.Second), 20)
	r.Use(middleware.Auth(cfg.JWTSecret, svc.Sessions.Resolve, svc.Agents.ResolveToken, svc.CLILogins.ResolveToken, svc.OAuth.ResolveToken, agentFailLimiter))
	r.Use(middleware.RequireAuth)
	r.Use(middleware.PathRateLimiter(map[string]*middleware.IPRateLimiter{
		// 5 attempts per minute per IP - brute-force protection. The service
		// also limits each sign-in address and each person's second factor,
		// which guesses spread across many addresses cannot get round.
		"POST /api/v1/auth/login":    middleware.NewIPRateLimiter(rate.Every(12*time.Second), 5),
		"POST /api/v1/auth/totp":     middleware.NewIPRateLimiter(rate.Every(12*time.Second), 5),
		"POST /api/v1/auth/recovery": middleware.NewIPRateLimiter(rate.Every(12*time.Second), 5),
		// 3 registrations per hour per IP - spam protection
		"POST /api/v1/auth/register": middleware.NewIPRateLimiter(rate.Limit(3.0/3600.0), 3),
		// CLI logins: a few a minute per IP to start, and polls at about the
		// interval the CLI is given (5s), with room for a few CLIs behind one
		// address.
		"POST /api/v1/cli/logins":       middleware.NewIPRateLimiter(rate.Every(10*time.Second), 6),
		"POST /api/v1/cli/logins/token": middleware.NewIPRateLimiter(rate.Every(time.Second), 20),
		// MCP clients registering themselves: registration grants nothing, but
		// each is a row, so a handful a minute per IP. Token requests come once
		// an hour per connection, with room for retries.
		"POST /api/v1/oauth/register": middleware.NewIPRateLimiter(rate.Every(10*time.Second), 5),
		"POST /api/v1/oauth/token":    middleware.NewIPRateLimiter(rate.Every(2*time.Second), 20),
	}))
	r.Use(middleware.OrgMember(func(ctx context.Context, orgID, userID uuid.UUID) error {
		_, err := svc.Orgs.MemberRole(ctx, orgID, userID)
		return err
	}))

	r.Use(middleware.HoldChanges(svc.K3s.Why))

	// Extension middleware, post-auth phase. Empty in CE builds. The principal
	// is in context by this point, which is what audit logging requires.
	for _, mw := range middlewareFor(PriorityBeforeAuth, PriorityAfterAuth) {
		r.Use(mw)
	}

	apiCfg := huma.DefaultConfig("Meshploy API", "1.0.0")
	apiCfg.Info.Description = "Meshploy internal developer platform API"
	apiCfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"bearer": {
			Type:         "http",
			Scheme:       "bearer",
			BearerFormat: "JWT",
		},
	}

	api := humachi.New(r, apiCfg)

	h := handler.New(cfg, svc)
	h.Register(api)
	h.RegisterRaw(r)

	stopBackground = func(wait time.Duration) { svc.Runners.Stop(wait) }

	var root http.Handler = r
	if svc.RegistryGuard != nil {
		// A registry's clients ask at /v2/ of whatever host they are given, so
		// it is served ahead of the API's own routes, sign-in and logs.
		root = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/v2/") {
				svc.RegistryGuard.ServeHTTP(w, req)
				return
			}
			r.ServeHTTP(w, req)
		})
	}
	return &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.APIPort),
		Handler: root,
	}
}

// stopBackground ends the work the server runs beside its requests that holds
// something outside the process: a runner pool's session with GitHub, which,
// left open, keeps the next start from listening for a minute.
var stopBackground = func(time.Duration) {}
