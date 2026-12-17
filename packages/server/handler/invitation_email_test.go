package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

// An emailed invitation's link is never told to the workspace's admins, not
// even once its email settings are gone; one made as a link is.
func TestEmailedInvitationsKeepTheirLink(t *testing.T) {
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
	owner, plain := person("owner", db.RoleOwner), person("plain", db.RoleMember)
	now := time.Now()
	invite := func(email string, emailed *time.Time) db.OrgInvitation {
		inv := db.OrgInvitation{OrgID: org.ID, Email: email, Role: db.RoleMember, Token: uuid.NewString(), InvitedBy: owner,
			ExpiresAt: now.Add(time.Hour), EmailedAt: emailed}
		must(t, database.Create(&inv).Error)
		return inv
	}
	sent, link := invite("sent@example.test", &now), invite("link@example.test", nil)

	path := "/api/v1/orgs/" + org.ID.String() + "/invitations"
	res := api.GetCtx(middleware.ContextWithUser(context.Background(), owner), path)
	var list []InvitationDTO
	must(t, json.Unmarshal(res.Body.Bytes(), &list))
	if len(list) != 2 {
		t.Fatalf("%d invitations: %s", len(list), res.Body)
	}
	for _, inv := range list {
		want := ""
		if inv.Email == link.Email {
			want = link.Token
		}
		if inv.Token != want || inv.Emailed != (want == "") {
			t.Errorf("%s: token %q, emailed %v", inv.Email, inv.Token, inv.Emailed)
		}
	}

	for caller, want := range map[uuid.UUID]int{owner: http.StatusConflict, plain: http.StatusForbidden} {
		if res := api.PostCtx(middleware.ContextWithUser(context.Background(), caller), path+"/"+sent.ID.String()+"/send"); res.Code != want {
			t.Errorf("sending: %d, want %d: %s", res.Code, want, res.Body)
		}
	}
}
