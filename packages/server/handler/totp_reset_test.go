package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// Resetting a member's two-factor answers each refusal with its own status,
// and who has two-factor on is told to owners and admins alone.
func TestResetMemberTOTPRoute(t *testing.T) {
	database := newAuthzTestDB(t)
	cfg := &config.Config{JWTSecret: "test-secret"}
	_, api := humatest.New(t)
	New(cfg, service.New(database, cfg)).registerOrgRoutes(api)
	hash, err := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	must(t, err)
	org := db.Organization{Name: "Home", Slug: "home"}
	must(t, database.Create(&org).Error)
	person := func(name string, role db.MemberRole) uuid.UUID {
		user := db.User{Username: name, Email: name + "@example.test", Password: string(hash), TOTPSecret: "JBSWY3DPEHPK3PXP", TOTPEnabled: true}
		must(t, database.Create(&user).Error)
		must(t, database.Create(&db.OrganizationMember{OrganizationID: org.ID, UserID: user.ID, Role: role}).Error)
		return user.ID
	}
	owner, admin, plain := person("owner", db.RoleOwner), person("admin", db.RoleAdmin), person("plain", db.RoleMember)
	members := "/api/v1/orgs/" + org.ID.String() + "/members"

	code, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
	must(t, err)
	bare := person("bare", db.RoleAdmin)
	must(t, database.Model(&db.User{}).Where("id = ?", bare).Update("totp_enabled", false).Error)

	for _, tc := range []struct {
		what           string
		caller, target uuid.UUID
		password, code string
		want           int
	}{
		{"a member", plain, admin, "password123", code, http.StatusForbidden},
		{"an admin, the owner", admin, owner, "password123", code, http.StatusForbidden},
		{"an admin without two-factor", bare, plain, "password123", code, http.StatusForbidden},
		{"oneself", owner, owner, "password123", code, http.StatusUnprocessableEntity},
		{"nobody", owner, uuid.New(), "password123", code, http.StatusNotFound},
		{"a wrong password", owner, plain, "wrong", code, http.StatusUnprocessableEntity},
		{"a wrong code", owner, plain, "password123", "abcdef", http.StatusUnprocessableEntity},
		{"an admin, a member", admin, plain, "password123", code, http.StatusNoContent},
		{"already off", admin, plain, "password123", code, http.StatusConflict},
	} {
		ctx := middleware.ContextWithUser(context.Background(), tc.caller)
		res := api.PostCtx(ctx, members+"/"+tc.target.String()+"/reset-totp", map[string]any{"password": tc.password, "code": tc.code})
		if res.Code != tc.want {
			t.Errorf("%s: %d, want %d: %s", tc.what, res.Code, tc.want, res.Body)
		}
	}

	// Guessing the caller's password stops after ten tries.
	guesser := person("guesser", db.RoleAdmin)
	target := person("target", db.RoleMember)
	for try := 1; try <= 11; try++ {
		want := http.StatusUnprocessableEntity
		if try == 11 {
			want = http.StatusTooManyRequests
		}
		res := api.PostCtx(middleware.ContextWithUser(context.Background(), guesser), members+"/"+target.String()+"/reset-totp", map[string]any{"password": "wrong", "code": code})
		if res.Code != want {
			t.Fatalf("try %d: %d, want %d: %s", try, res.Code, want, res.Body)
		}
	}

	h := New(cfg, service.New(database, cfg))
	// Someone who is in another organization too: whether they use two-factor
	// is not told here.
	away := person("away", db.RoleMember)
	other := db.Organization{Name: "Other", Slug: "other"}
	must(t, database.Create(&other).Error)
	must(t, database.Create(&db.OrganizationMember{OrganizationID: other.ID, UserID: away, Role: db.RoleMember}).Error)
	for caller, want := range map[uuid.UUID]int{owner: 4, admin: 4, plain: 0} {
		out, err := h.ListMembers(middleware.ContextWithUser(context.Background(), caller), &OrgPathInput{OrgID: org.ID.String()})
		must(t, err)
		on := 0
		for _, m := range out.Body {
			if m.TOTPEnabled != nil && *m.TOTPEnabled {
				on++
			}
			if told := m.TOTPEnabled != nil; told != (caller != plain && m.UserID != away.String()) {
				t.Errorf("%s is told of %s's two-factor: %v", caller, m.UserName, told)
			}
		}
		if on != want {
			t.Errorf("%s sees two-factor on for %d, want %d", caller, on, want)
		}
	}

	// A plain member is not told, so the list does not look it up for them.
	lookups := 0
	must(t, database.Callback().Query().Before("gorm:query").Register("count-elsewhere", func(q *gorm.DB) {
		if _, ok := q.Statement.Dest.(*[]uuid.UUID); ok {
			lookups++
		}
	}))
	_, err = h.ListMembers(middleware.ContextWithUser(context.Background(), plain), &OrgPathInput{OrgID: org.ID.String()})
	must(t, err)
	if lookups != 0 {
		t.Errorf("a plain member's list looked up who is elsewhere %d times", lookups)
	}
}
