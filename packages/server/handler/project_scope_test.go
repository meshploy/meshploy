package handler

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

// A key that does what asks to confirm is given only by a person who just
// confirmed, and no agent hands such power on: not may_confirm, not an admin
// agent, not a key of one.
func TestPowerOverAgentsStaysWithPeople(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	admin := f.person(t, "admin", db.RoleAdmin)
	trusted := f.agent(t, "trusted", db.RoleMember)
	must(t, f.database.Model(&db.User{}).Where("id = ?", trusted).Update("may_confirm", true).Error)
	boss := f.agent(t, "boss", db.RoleAdmin)
	must(t, f.database.Model(&db.User{}).Where("id = ?", boss).Update("may_confirm", true).Error)
	other := f.agent(t, "other", db.RoleMember)
	root := f.agent(t, "root", db.RoleAdmin)
	agents := "/api/v1/orgs/" + f.org.ID.String() + "/agents"

	resp := f.api.PostCtx(f.session(t, admin, 20*time.Minute), agents+"/"+trusted.String()+"/tokens", map[string]any{"name": "ci"}).Result()
	if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
		t.Errorf("a key for an agent that may confirm, from an old sign-in: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}

	byAgent := as(boss, middleware.CredentialAgent)
	for _, c := range []struct {
		name, method, path string
		body               any
	}{
		{"allow another agent what asks to confirm", "PATCH", agents + "/" + other.String(), map[string]any{"may_confirm": true}},
		{"create an admin agent", "POST", agents, map[string]any{"name": "root2", "role": "admin"}},
		{"give an admin agent a key", "POST", agents + "/" + root.String() + "/tokens", map[string]any{"name": "k"}},
		{"give an agent that may confirm a key", "POST", agents + "/" + trusted.String() + "/tokens", map[string]any{"name": "k"}},
	} {
		if code := f.api.DoCtx(byAgent, c.method, c.path, c.body).Code; code != http.StatusForbidden {
			t.Errorf("an agent may %s: %d, want 403", c.name, code)
		}
	}
	if code := f.api.PatchCtx(byAgent, agents+"/"+boss.String(), map[string]any{"may_confirm": false}).Code; code != http.StatusNoContent {
		t.Errorf("an agent turning its own off: %d, want 204", code)
	}
}

// Someone given a level alone reads the project's levels, which is how the
// CLI finds that level by its name; the rest of the project stays closed.
func TestALevelsMemberReadsTheProjectsLevels(t *testing.T) {
	g := newScopeRig(t)
	prod, staging := g.theirs.id("projects"), g.theirs.id("level_id")
	must(t, g.database.Create(&db.Project{OrganizationID: g.theirs.id("orgs"), Name: "theirs", Slug: "theirs-dev", ParentProjectID: &prod, EnvLevel: 2, EnvName: "dev"}).Error)
	ci := g.join("ci", db.RoleMember, db.UserAgent)
	grant := func(rt db.ResourceType, id uuid.UUID, action db.ResourceAction) {
		t.Helper()
		must(t, g.database.Where("user_id = ?", ci).Delete(&db.ResourcePermission{}).Error)
		must(t, g.database.Create(&db.ResourcePermission{OrganizationID: g.theirs.id("orgs"), UserID: ci, ResourceType: rt, ResourceID: id, Action: action}).Error)
	}
	reads := func(what string, only uuid.UUID) {
		t.Helper()
		code, body := g.do(ci, middleware.CredentialAgent, "GET", g.across+"/environments", "")
		var levels []service.EnvironmentLevel
		must(t, json.Unmarshal([]byte(body), &levels))
		if code != http.StatusOK || len(levels) != 1 || levels[0].ProjectID != only {
			t.Errorf("%s: %d %+v, want %s alone", what, code, levels, only)
		}
	}

	// The projects list names the same ones, under their project.
	lists := func(what string, as uuid.UUID, want ...string) {
		t.Helper()
		_, body := g.do(as, middleware.CredentialAgent, "GET", "/api/v1/orgs/"+g.theirs["org"]+"/projects", "")
		var projects []service.ProjectWithCounts
		must(t, json.Unmarshal([]byte(body), &projects))
		var got []string
		for _, p := range projects {
			for _, l := range p.Levels {
				if p.ID == prod {
					got = append(got, l.Namespace)
				}
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: levels listed %v, want %v", what, got, want)
		}
	}
	lists("the owner", g.owner, "theirs-staging", "theirs-dev")

	grant(db.ResourceProject, staging, db.ActionDeploy)
	reads("given staging", staging)
	lists("given staging", ci, "theirs-staging")
	g.want(http.StatusForbidden, ci, "the project itself", "GET", g.across, "")
	grant(db.ResourceService, g.theirs.id("services"), db.ActionView)
	reads("given a service of production", prod)
	lists("given a service of production", ci)
	grant(db.ResourceProject, prod, db.ActionView)
	lists("given the project", ci, "theirs-staging", "theirs-dev")
	must(t, g.database.Where("user_id = ?", ci).Delete(&db.ResourcePermission{}).Error)
	g.want(http.StatusForbidden, ci, "with no grant left", "GET", g.across+"/environments", "")
}

// An agent's action that asks to confirm is let through only where the
// organization will be told of it: a route served without that is refused.
func TestAnAgentIsRefusedWhereNoOneWouldBeTold(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.registerOrgRoutes(f.api) // without Register's tellConfirmed
	bot := f.agent(t, "bot", db.RoleAdmin)
	must(t, f.database.Model(&db.User{}).Where("id = ?", bot).Update("may_confirm", true).Error)
	leaving := f.person(t, "leaving", db.RoleMember)
	if resp := f.remove(as(bot, middleware.CredentialAgent), leaving); resp.StatusCode != http.StatusForbidden {
		t.Errorf("removing someone unseen: %d, want 403", resp.StatusCode)
	}
}

// Every right on production alone opens what is in it. The project itself, its
// other levels, and what goes across them stay closed.
func TestProductionAloneIsNotTheProject(t *testing.T) {
	g := newScopeRig(t)
	prod, staging := g.theirs.id("projects"), g.theirs.id("level_id")
	prodOnly := g.join("prod-only", db.RoleMember, db.UserHuman)
	for _, a := range []db.ResourceAction{db.ActionView, db.ActionDeploy, db.ActionCreate, db.ActionUpdate, db.ActionDelete} {
		must(t, g.database.Create(&db.ResourcePermission{OrganizationID: g.theirs.id("orgs"), UserID: prodOnly, ResourceType: db.ResourceProduction, ResourceID: prod, Action: a}).Error)
	}
	base := "/api/v1/orgs/" + g.theirs["org"] + "/projects/"
	at, below := base+prod.String(), base+staging.String()
	group := "/promotion-groups/" + g.theirs.id("promotion-groups").String()
	inGroup := group + "/services/" + g.theirs[norm("promotion-groups")+"/"+norm("services")]
	conn := db.GitIntegration{OrganizationID: g.theirs.id("orgs"), Provider: "gitea", AuthMethod: "pat", Name: "theirs", BaseURL: "http://127.0.0.1:1", ProjectID: &prod}
	must(t, g.database.Create(&conn).Error)
	connections := "/api/v1/orgs/" + g.theirs["org"] + "/git-integrations"

	for _, path := range []string{"", "/environments", "/board", "/map", "/sandbox", "/services", "/stacks", "/jobs", "/routes", "/tcp-routes",
		"/volumes", "/variable-groups", "/config-files", "/image-retention", "/promotion-groups", "/services/" + g.theirs["service"]} {
		g.want(http.StatusOK, prodOnly, "read production"+path, "GET", at+path, "")
	}
	g.want(http.StatusOK, prodOnly, "add to production", "POST", at+"/variable-groups", `{"name":"shared"}`)
	// Their computer joins it, and what they add to it builds from the
	// project's git connection, which they do not change.
	g.want(http.StatusOK, prodOnly, "join their computer", "POST", at+"/join-tokens", `{"label":"laptop"}`)
	if _, body := g.do(prodOnly, middleware.CredentialSession, "GET", connections, ""); !strings.Contains(body, conn.ID.String()) {
		t.Errorf("the project's git connection is not listed: %.200s", body)
	}
	if code, _ := g.do(prodOnly, middleware.CredentialSession, "GET", connections+"/"+conn.ID.String()+"/repos", ""); code == http.StatusNotFound {
		t.Error("the project's git connection cannot be built from")
	}
	g.want(http.StatusNotFound, prodOnly, "delete the git connection", "DELETE", connections+"/"+conn.ID.String(), "")

	for _, c := range []struct{ method, path, body string }{
		{"PATCH", "", `{"name":"mine"}`},
		{"DELETE", "", ""},
		{"POST", "/environments", `{"name":"dev","relative_to":"` + prod.String() + `","placement":"below"}`},
		{"PATCH", "/environment", `{"name":"live"}`},
		{"DELETE", "/environment", ""},
		{"POST", "/promotion-groups", `{"name":"g","service_ids":["` + g.theirs["service"] + `"],"path":["` + staging.String() + `","` + prod.String() + `"]}`},
		{"PATCH", group, `{"name":"g"}`},
		{"POST", group + "/services", `{"service_ids":["` + g.theirs["service"] + `"]}`},
		{"DELETE", inGroup, ""},
		{"DELETE", group, ""},
		{"POST", "/services/" + g.theirs["service"] + "/copy-to-level", `{"level_id":"` + staging.String() + `"}`},
		{"POST", "/services/" + g.theirs["service"] + "/bring-down", `{"level_id":"` + staging.String() + `"}`},
		{"POST", "/own-database", `{"source_service_id":"` + g.theirs["service"] + `","mode":"empty"}`},
		{"GET", "/preview-settings", ""},
		{"PUT", "/preview-settings", `{"base_level_id":"` + prod.String() + `"}`},
		{"DELETE", "/preview-settings", ""},
		{"POST", "/previews/sync", ""},
		{"DELETE", "/previews/" + g.theirs.id("previews").String(), ""},
	} {
		if code, out := g.do(prodOnly, middleware.CredentialSession, c.method, at+c.path, c.body); code != http.StatusForbidden {
			t.Errorf("%s %s on the project itself: %d %.200s, want 403", c.method, c.path, code, out)
		}
	}
	for _, path := range []string{"", "/services", "/variable-groups", "/map"} {
		g.want(http.StatusForbidden, prodOnly, "read staging"+path, "GET", below+path, "")
	}

	// The console is told apart what they may do in it and to it, and names
	// no level they cannot open.
	_, body := g.do(prodOnly, middleware.CredentialSession, "GET", at, "")
	var got service.ProjectWithCounts
	must(t, json.Unmarshal([]byte(body), &got))
	if got.Limited || len(got.Can) != 0 || len(got.CanInside) != 5 {
		t.Errorf("limited %v, can %v, can inside %v", got.Limited, got.Can, got.CanInside)
	}
	_, body = g.do(prodOnly, middleware.CredentialSession, "GET", at+"/environments", "")
	var levels []service.EnvironmentLevel
	must(t, json.Unmarshal([]byte(body), &levels))
	if len(levels) != 1 || levels[0].ProjectID != prod {
		t.Errorf("levels read: %+v, want production alone", levels)
	}
	_, body = g.do(prodOnly, middleware.CredentialSession, "GET", "/api/v1/orgs/"+g.theirs["org"]+"/projects", "")
	var projects []service.ProjectWithCounts
	must(t, json.Unmarshal([]byte(body), &projects))
	if len(projects) != 1 || projects[0].Limited || len(projects[0].Levels) != 0 {
		t.Errorf("projects listed: %+v", projects)
	}

	// Who has it is listed apart from who has the project.
	for path, want := range map[string]int{"/productions/": 5, "/projects/": 0} {
		_, body = g.do(g.owner, middleware.CredentialSession, "GET", "/api/v1/orgs/"+g.theirs["org"]+path+prod.String()+"/permissions", "")
		var rows []PermissionsWithUserDTO
		must(t, json.Unmarshal([]byte(body), &rows))
		if len(rows) != want {
			t.Errorf("%s: %d grants listed, want %d", path, len(rows), want)
		}
	}
}

// Promoting changes the level above: staging alone is not enough, and with it
// production alone is.
func TestPromotingTakesBothLevels(t *testing.T) {
	g := newScopeRig(t)
	org, prod, staging := g.theirs.id("orgs"), g.theirs.id("projects"), g.theirs.id("level_id")
	group := db.PromotionGroup{ProjectID: prod, Name: "both", Path: db.StringArray{staging.String(), prod.String()}}
	must(t, g.database.Create(&group).Error)
	dev := g.join("dev", db.RoleMember, db.UserHuman)
	grant := func(rt db.ResourceType, id uuid.UUID) {
		t.Helper()
		must(t, g.database.Create(&db.ResourcePermission{OrganizationID: org, UserID: dev, ResourceType: rt, ResourceID: id, Action: db.ActionUpdate}).Error)
	}
	promote := "/api/v1/orgs/" + g.theirs["org"] + "/projects/" + staging.String() + "/promotion-groups/" + group.ID.String() + "/promote"

	grant(db.ResourceProject, staging)
	g.want(http.StatusForbidden, dev, "staging alone", "POST", promote, "")
	grant(db.ResourceProduction, prod)
	if code, out := g.do(dev, middleware.CredentialSession, "POST", promote, ""); code == http.StatusForbidden {
		t.Errorf("staging and production: %d %.200s", code, out)
	}
}

// A grant from another source says so in both lists: it is changed there, and
// revoking it here would do nothing.
func TestADerivedGrantSaysWhereItComesFrom(t *testing.T) {
	g := newScopeRig(t)
	org, prod := g.theirs.id("orgs"), g.theirs.id("projects")
	ravi := g.join("derived", db.RoleMember, db.UserHuman)
	must(t, g.database.Create(&db.ResourcePermission{OrganizationID: org, UserID: ravi, ResourceType: db.ResourceProject, ResourceID: prod,
		Action: db.ActionView, Source: "crew:" + uuid.NewString()}).Error)
	for _, path := range []string{"/members/" + ravi.String(), "/projects/" + prod.String()} {
		_, body := g.do(g.owner, middleware.CredentialSession, "GET", "/api/v1/orgs/"+g.theirs["org"]+path+"/permissions", "")
		if !strings.Contains(body, `"via":{"kind":"crew"`) {
			t.Errorf("%s: %s, want where it comes from", path, body)
		}
	}
}
