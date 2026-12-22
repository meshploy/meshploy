package handler

import (
	"encoding/json"
	"net/http"
	"slices"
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
