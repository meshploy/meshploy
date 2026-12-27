package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

func TestOnlyAWorkspacesAdminsReadAndTurnItsFeatures(t *testing.T) {
	database := newAuthzTestDB(t)
	cfg := &config.Config{JWTSecret: "test-secret"}
	_, api := humatest.New(t)
	h := New(cfg, service.New(database, cfg))
	h.registerFeatureRoutes(api)
	h.registerPreviewRoutes(api)
	org, elsewhere := db.Organization{Name: "Home", Slug: "home"}, db.Organization{Name: "Away", Slug: "away"}
	must(t, database.Create(&org).Error)
	must(t, database.Create(&elsewhere).Error)
	person := func(name string, in uuid.UUID, role db.MemberRole) context.Context {
		user := db.User{Username: name, Email: name + "@example.test"}
		must(t, database.Create(&user).Error)
		must(t, database.Create(&db.OrganizationMember{OrganizationID: in, UserID: user.ID, Role: role}).Error)
		return middleware.ContextWithUser(context.Background(), user.ID)
	}
	admin := person("admin", org.ID, db.RoleAdmin)
	path := "/api/v1/orgs/" + org.ID.String() + "/features"
	on, off := map[string]any{"enabled": true}, map[string]any{"enabled": false}

	for name, ctx := range map[string]context.Context{
		"a member":                  person("member", org.ID, db.RoleMember),
		"another workspace's owner": person("stranger", elsewhere.ID, db.RoleOwner),
	} {
		for what, code := range map[string]int{
			"reads": api.GetCtx(ctx, path).Code, "turns on": api.PutCtx(ctx, path+"/previews", on).Code,
		} {
			if code != http.StatusForbidden && code != http.StatusNotFound {
				t.Errorf("%s %s: %d", name, what, code)
			}
		}
	}
	if code := api.PutCtx(admin, path+"/nothing", on).Code; code != http.StatusUnprocessableEntity {
		t.Errorf("an unknown feature: %d", code)
	}

	project := db.Project{OrganizationID: org.ID, Name: "Shop", Slug: "shop"}
	must(t, database.Create(&project).Error)
	settings := "/api/v1/orgs/" + org.ID.String() + "/projects/" + project.ID.String() + "/preview-settings"
	body := map[string]any{"base_level_id": project.ID.String()}
	for _, step := range []struct {
		what, path string
		body       map[string]any
		want       int
	}{
		{"previews for a project while off", settings, body, http.StatusConflict},
		{"turning previews on", path + "/previews", on, http.StatusOK},
		{"previews for a project", settings, body, http.StatusOK},
		{"turning previews off in use", path + "/previews", off, http.StatusConflict},
	} {
		if got := api.PutCtx(admin, step.path, step.body); got.Code != step.want {
			t.Errorf("%s: %d, want %d: %s", step.what, got.Code, step.want, got.Body)
		}
	}
	var list []service.WorkspaceFeatureView
	must(t, json.Unmarshal(api.GetCtx(admin, path).Body.Bytes(), &list))
	if len(list) != 2 || list[0].Enabled || !list[1].Enabled || len(list[1].UsedBy) != 1 || list[1].UsedBy[0].Name != "Shop" {
		t.Errorf("features: %+v", list)
	}
}
