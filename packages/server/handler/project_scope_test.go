package handler

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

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
