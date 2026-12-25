package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
	"golang.org/x/crypto/bcrypt"
)

// One try too many at a password or a code is answered 429, and a wrong one
// as before, on every route that asks a signed-in person for either.
func TestTooManyTriesWhileSignedInIs429(t *testing.T) {
	database := newAuthzTestDB(t)
	cfg := &config.Config{JWTSecret: "test-secret"}
	_, api := humatest.New(t)
	h := New(cfg, service.New(database, cfg))
	h.registerAuthRoutes(api)
	h.registerReauthRoutes(api)
	hash, err := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}

	const secret = "JBSWY3DPEHPK3PXP"
	code := map[string]any{"code": "abcdef"}
	for _, tc := range []struct {
		method, path string
		body         map[string]any
		enabled      bool
		wrong        int
	}{
		{http.MethodPatch, "/api/v1/me/password", map[string]any{"current_password": "wrong", "new_password": "password456"}, false, 422},
		{http.MethodPost, "/api/v1/me/totp/setup", map[string]any{"password": "wrong"}, false, 422},
		{http.MethodPost, "/api/v1/me/totp/enable", code, false, 400},
		{http.MethodPost, "/api/v1/me/recovery-codes/regenerate", code, true, 400},
		{http.MethodDelete, "/api/v1/me/totp", code, true, 400},
		// Confirming it's you: the password without two-factor, the code with.
		{http.MethodPost, "/api/v1/me/reauth", map[string]any{"password": "wrong"}, false, 422},
		{http.MethodPost, "/api/v1/me/reauth", code, true, 422},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			// A person each, so each has every try.
			name := uuid.NewString()
			user := db.User{Username: name, Email: name + "@example.test", Password: string(hash), TOTPSecret: secret, TOTPEnabled: tc.enabled}
			if err := database.Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			ctx := middleware.ContextWithUser(context.Background(), user.ID)
			for try := 1; try <= 11; try++ {
				got := api.DoCtx(ctx, tc.method, tc.path, tc.body).Code
				if got == http.StatusTooManyRequests && try > 1 {
					return
				}
				if got != tc.wrong {
					t.Fatalf("try %d answered %d, want %d", try, got, tc.wrong)
				}
			}
			t.Fatal("eleven wrong tries and never a 429")
		})
	}
}
