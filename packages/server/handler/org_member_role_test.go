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
)

func TestOnlyTheOwnerDemotesOrRemovesAnotherAdmin(t *testing.T) {
	database := newAuthzTestDB(t)
	cfg := &config.Config{JWTSecret: "test-secret"}
	_, api := humatest.New(t)
	New(cfg, service.New(database, cfg)).registerOrgRoutes(api)
	org := db.Organization{Name: "Home", Slug: "home"}
	must(t, database.Create(&org).Error)
	person := func(name string, role db.MemberRole) uuid.UUID {
		user := db.User{Username: name, Email: name + "@example.test"}
		must(t, database.Create(&user).Error)
		must(t, database.Create(&db.OrganizationMember{OrganizationID: org.ID, UserID: user.ID, Role: role}).Error)
		return user.ID
	}
	owner, admin, other := person("owner", db.RoleOwner), person("admin", db.RoleAdmin), person("other", db.RoleAdmin)
	plain, leaver, peer := person("plain", db.RoleMember), person("leaver", db.RoleAdmin), person("peer", db.RoleMember)

	for _, step := range []struct {
		what           string
		caller, target uuid.UUID
		role           string // empty removes them
		refused        bool
	}{
		{"a member removes an admin", plain, leaver, "", true},
		{"a member removes another", plain, peer, "", true},
		{"an admin removes the owner", admin, owner, "", true},
		{"an admin demotes another", admin, other, "member", true},
		{"an admin removes another", admin, other, "", true},
		{"an admin appoints an admin", admin, plain, "admin", false},
		{"the owner demotes an admin", owner, plain, "member", false},
		{"an admin removes a member", admin, plain, "", false},
		{"the owner removes an admin", owner, other, "", false},
		{"an admin leaves", leaver, leaver, "", false},
		{"an admin steps down", admin, admin, "member", false},
	} {
		// A sign-in made just now, which removing someone asks for.
		ctx := withSession(t, database, middleware.ContextWithUser(context.Background(), step.caller), step.caller, 0)
		path := "/api/v1/orgs/" + org.ID.String() + "/members/" + step.target.String()
		want := http.StatusNoContent
		if step.role == "" {
			want = http.StatusOK // a removal answers what went with them
		}
		if step.refused {
			want = http.StatusForbidden
		}
		var got int
		if step.role == "" {
			got = api.DeleteCtx(ctx, path).Code
		} else {
			got = api.PatchCtx(ctx, path, map[string]any{"role": step.role}).Code
		}
		if got != want {
			t.Errorf("%s: %d, want %d", step.what, got, want)
		}
	}
}
