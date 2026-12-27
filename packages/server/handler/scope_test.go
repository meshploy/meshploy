package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
	"gorm.io/gorm"
)

// scopeRig is one organization with two projects, its owner, and a member who
// may do anything to the first project and nothing to the second.
type scopeRig struct {
	t               *testing.T
	database        *gorm.DB
	router          http.Handler
	svc             *service.Services
	mine, theirs    idSet
	owner, member   uuid.UUID
	project, across string
	stranger        idSet
	strangerOwner   uuid.UUID
}

func newScopeRig(t *testing.T) *scopeRig {
	database := newAuthzTestDB(t)
	org, owner := seedOrg(t, database, "one")
	g := &scopeRig{t: t, database: database, owner: owner, member: org.id("members"),
		mine: seedProject(t, database, org, "mine"), theirs: seedProject(t, database, org, "theirs")}
	for _, action := range []db.ResourceAction{db.ActionView, db.ActionCreate, db.ActionUpdate, db.ActionDelete} {
		g.grant(db.ResourceProject, g.mine.id("projects"), action)
	}
	base := "/api/v1/orgs/" + org["org"] + "/projects/"
	g.project, g.across = base+g.mine["project"], base+g.theirs["project"]

	cfg := &config.Config{JWTSecret: "test-secret"}
	g.svc = service.New(database, cfg)
	h := New(cfg, g.svc)
	r := chi.NewRouter()
	h.Register(humachi.New(r, huma.DefaultConfig("test", "1")))
	h.RegisterRaw(r)
	g.router = r
	return g
}

func (g *scopeRig) grant(rt db.ResourceType, id uuid.UUID, action db.ResourceAction) {
	g.t.Helper()
	must(g.t, g.database.Create(&db.ResourcePermission{OrganizationID: g.mine.id("orgs"), UserID: g.member,
		ResourceType: rt, ResourceID: id, Action: action}).Error)
}

// other is a second organization, made once, and its owner.
func (g *scopeRig) other() idSet {
	if g.stranger == nil {
		g.stranger, g.strangerOwner = seedOrg(g.t, g.database, "two")
	}
	return g.stranger
}

// join adds someone, or an agent, to the organization.
func (g *scopeRig) join(name string, role db.MemberRole, kind db.UserType) uuid.UUID {
	g.t.Helper()
	return addMember(g.t, g.database, g.mine.id("orgs"), name, role, kind)
}

// do sends a call as someone signed in to the console, or as an assistant
// connected through MCP when via is CredentialOAuth.
func (g *scopeRig) do(as uuid.UUID, via middleware.Credential, method, path, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	ctx := middleware.ContextWithCredential(middleware.ContextWithUser(req.Context(), as), via)
	if via == middleware.CredentialSession {
		// Signed in just now, so what asks to confirm it's them goes through.
		ctx = withSession(g.t, g.database, ctx, as, 0)
	}
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	g.router.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (g *scopeRig) want(code int, as uuid.UUID, what, method, path, body string) {
	g.t.Helper()
	if got, out := g.do(as, middleware.CredentialSession, method, path, body); got != code {
		g.t.Errorf("%s: %d, want %d: %.200s", what, got, code, out)
	}
}

// A group is attached from its own project or its levels, or when another
// service publishes it and the caller may view that service.
func TestAttachingAVariableGroup(t *testing.T) {
	g := newScopeRig(t)
	level := db.VariableGroup{ProjectID: g.mine.id("level_id"), Name: "staging"}
	must(t, g.database.Create(&level).Error)
	publisher := g.theirs.id("services")
	published := db.VariableGroup{ProjectID: g.theirs.id("projects"), ServiceID: &publisher, Name: "APP", SystemManaged: true}
	must(t, g.database.Create(&published).Error)
	body := func(id uuid.UUID) string { return `{"group_id":"` + id.String() + `"}` }

	for _, at := range []string{g.project + "/services/" + g.mine["service"], g.project + "/jobs/" + g.mine["job"]} {
		groups := at + "/variable-groups"
		g.want(204, g.member, "a group of its own project", "POST", groups, body(g.mine.id("variable-groups")))
		g.want(204, g.member, "a group of a level of it", "POST", groups, body(level.ID))
		g.want(404, g.owner, "another project's shared group", "POST", groups, body(g.theirs.id("variable-groups")))
		g.want(403, g.member, "a published group of a service they may not view", "POST", groups, body(published.ID))
		// Detaching removes the service's own row only: one not attached is done already.
		g.want(204, g.owner, "detaching one that is not attached", "DELETE", groups+"/"+published.ID.String(), "")
		g.want(204, g.owner, "detaching one that exists nowhere", "DELETE", groups+"/"+uuid.NewString(), "")
		g.want(204, g.owner, "a published group, by the owner", "POST", groups, body(published.ID))
		g.want(204, g.member, "detaching another project's group from one's own", "DELETE", groups+"/"+published.ID.String(), "")
	}
	g.grant(db.ResourceService, publisher, db.ActionView)
	g.want(204, g.member, "a published group of a service they may view", "POST",
		g.project+"/services/"+g.mine["service"]+"/variable-groups", body(published.ID))

	// A published group of the same project still takes view on its service:
	// it carries that service's secrets.
	solo := g.join("solo", db.RoleMember, db.UserHuman)
	must(t, g.database.Create(&db.ResourcePermission{OrganizationID: g.mine.id("orgs"), UserID: solo,
		ResourceType: db.ResourceService, ResourceID: g.mine.id("services"), Action: db.ActionUpdate}).Error)
	database := db.Service{ProjectID: g.mine.id("projects"), Name: "db", Slug: "db"}
	must(t, g.database.Create(&database).Error)
	secrets := db.VariableGroup{ProjectID: g.mine.id("projects"), ServiceID: &database.ID, Name: "DB", SystemManaged: true}
	must(t, g.database.Create(&secrets).Error)
	groups := g.project + "/services/" + g.mine["service"] + "/variable-groups"
	g.want(403, solo, "a published group of its project, without view on its service", "POST", groups, body(secrets.ID))
	must(t, g.database.Create(&db.ResourcePermission{OrganizationID: g.mine.id("orgs"), UserID: solo,
		ResourceType: db.ResourceService, ResourceID: database.ID, Action: db.ActionView}).Error)
	g.want(204, solo, "a published group of its project, with view on its service", "POST", groups, body(secrets.ID))

	// Another organization's published group is not found, as one that exists nowhere.
	stranger := seedProject(t, g.database, g.other(), "stranger")
	theirs := stranger.id("services")
	abroad := db.VariableGroup{ProjectID: stranger.id("projects"), ServiceID: &theirs, Name: "BANK", SystemManaged: true}
	must(t, g.database.Create(&abroad).Error)
	for _, id := range []uuid.UUID{abroad.ID, uuid.New()} {
		g.want(404, g.owner, "a group of another organization", "POST", g.project+"/services/"+g.mine["service"]+"/variable-groups", body(id))
	}
}

// A route or a TCP port leads to a service of another project only for
// someone who may change that service.
func TestRoutingToAnotherProjectsService(t *testing.T) {
	g := newScopeRig(t)
	type call struct {
		what, method, path, body string
		ok                       int
	}
	to := func(service string) []call {
		target := `"service_id":"` + service + `"`
		return []call{
			{"a route", "POST", g.project + "/routes", `{"zone":"public","domain_id":"` + g.mine["domain"] + `","subdomain":"SUB","targets":[{"path":"/","strip_path":false,` + target + `}]}`, 200},
			{"a target", "POST", g.project + "/routes/" + g.mine["route"] + "/targets", `{"path":"/SUB","strip_path":false,` + target + `}`, 200},
			{"a changed target", "PATCH", g.project + "/routes/" + g.mine["route"] + "/targets/" + g.mine["target"], `{"path":"/","strip_path":false,` + target + `}`, 200},
			{"a TCP port", "POST", g.project + "/tcp-routes", `{"zone":"mesh","gateway_port":PORT,"service_port":80,` + target + `}`, 201},
		}
	}
	calls := to(g.theirs["service"])
	run := func(as uuid.UUID, sub, port string, code func(ok int) int) {
		for _, c := range calls {
			g.want(code(c.ok), as, sub+": "+c.what, c.method, c.path, strings.NewReplacer("SUB", sub, "PORT", port).Replace(c.body))
		}
	}
	refused := func(int) int { return 403 }
	allowed := func(ok int) int { return ok }
	run(g.member, "no-grant", "21001", refused)
	g.grant(db.ResourceService, g.theirs.id("services"), db.ActionView)
	run(g.member, "may-view", "21002", refused)
	g.grant(db.ResourceService, g.theirs.id("services"), db.ActionUpdate)
	run(g.member, "may-update", "21003", allowed)
	run(g.owner, "owner", "21004", allowed)

	// Another organization's service is not found, as one that exists nowhere:
	// a 403 would tell that it exists.
	stranger := seedProject(t, g.database, g.other(), "stranger")
	for i, service := range []string{stranger["service"], uuid.NewString()} {
		calls = to(service)
		run(g.owner, fmt.Sprintf("elsewhere-%d", i), fmt.Sprint(21005+i), func(int) int { return 404 })
	}
}

// Publishing serves what a paused route leads to: one leading to another
// project's service takes update on that service, as making it would.
func TestPublishingARouteToAnotherProjectsService(t *testing.T) {
	g := newScopeRig(t)
	target := `"service_id":"` + g.theirs["service"] + `"`
	id := func(code int, out string) string {
		var v struct {
			ID string `json:"id"`
		}
		must(t, json.Unmarshal([]byte(out), &v))
		if code >= 300 || v.ID == "" {
			t.Fatalf("made nothing: %d %s", code, out)
		}
		return v.ID
	}
	route := id(g.do(g.owner, middleware.CredentialSession, "POST", g.project+"/routes", `{"zone":"public","domain_id":"`+g.mine["domain"]+`","subdomain":"paused","published":false,"targets":[{"path":"/","strip_path":false,`+target+`}]}`))
	port := id(g.do(g.owner, middleware.CredentialSession, "POST", g.project+"/tcp-routes", `{"zone":"mesh","gateway_port":21101,"service_port":80,"published":false,`+target+`}`))
	for _, c := range []struct{ what, path string }{{"a route", g.project + "/routes/" + route}, {"a TCP port", g.project + "/tcp-routes/" + port}} {
		g.want(403, g.member, c.what+" published, without update on its service", "POST", c.path+"/publish", "")
	}
	g.grant(db.ResourceService, g.theirs.id("services"), db.ActionUpdate)
	g.want(200, g.member, "a route published, with update on its service", "POST", g.project+"/routes/"+route+"/publish", "")
	g.want(200, g.member, "a TCP port published, with update on its service", "POST", g.project+"/tcp-routes/"+port+"/publish", "")
}

// A path is checked as it is routed: a level is its own project, and an id
// written with escapes or capitals is the same id.
func TestAPathIsCheckedHoweverItIsWritten(t *testing.T) {
	g := newScopeRig(t)
	volume := g.theirs["volume"]
	escaped := fmt.Sprintf("%%%02X", volume[0]) + volume[1:]
	g.want(200, g.owner, "a volume under its project", "GET", g.across+"/volumes/"+volume+"/backup", "")
	g.want(200, g.owner, "the same, escaped", "GET", g.across+"/volumes/"+escaped+"/backup", "")
	for _, id := range []string{volume, strings.ToUpper(volume), escaped, "urn:uuid:" + volume, strings.ReplaceAll(volume, "-", "")} {
		g.want(404, g.owner, "a volume under another project, as "+id, "GET", g.project+"/volumes/"+id+"/backup", "")
	}
	logs := "/services/" + g.theirs["service"] + "/deployments/" + g.theirs["deployment"] + "/logs/stream"
	g.want(200, g.owner, "a raw route under its project", "GET", g.across+logs, "")
	g.want(404, g.owner, "a raw route under another project", "GET", g.project+logs, "")

	staging := db.Service{ProjectID: g.mine.id("level_id"), Name: "app", Slug: "app"}
	must(t, g.database.Create(&staging).Error)
	level := strings.Replace(g.project, g.mine["project"], g.mine["level"], 1)
	g.want(200, g.member, "a level's service under the level", "GET", level+"/services/"+staging.ID.String(), "")
	g.want(404, g.member, "a level's service under its project", "GET", g.project+"/services/"+staging.ID.String(), "")
}

// The edge fallback sends unrouted hostnames anywhere for the whole install:
// it is the server's organization's, whose admins and agents (the migration's
// among them) move it, and no other organization's.
func TestOnlyTheServersOrganizationMovesTheEdgeFallback(t *testing.T) {
	g := newScopeRig(t)
	tenant := g.other()
	tenantOwner := g.strangerOwner
	admin := g.join("admin", db.RoleAdmin, db.UserHuman)
	migration := g.join("dokploy-migration", db.RoleAdmin, db.UserAgent)
	fallback := func(org string) string { return "/api/v1/orgs/" + org + "/edge-fallback" }
	body := `{"upstream":"203.0.113.9:80","hostnames":["bank.example.test"]}`

	g.want(403, tenantOwner, "another organization's owner sets it", "PUT", fallback(tenant["org"]), body)
	g.want(403, tenantOwner, "another organization's owner clears it", "DELETE", fallback(tenant["org"]), "")
	g.want(403, g.member, "a member sets it", "PUT", fallback(g.mine["org"]), body)
	g.want(200, g.owner, "the server's owner sets it", "PUT", fallback(g.mine["org"]), body)
	g.want(200, admin, "an admin sets it", "PUT", fallback(g.mine["org"]), body)
	g.want(200, migration, "the migration's agent sets it", "PUT", fallback(g.mine["org"]), body)
	g.want(204, migration, "the migration's agent clears it", "DELETE", fallback(g.mine["org"]), "")
	g.want(200, admin, "an admin reads it", "GET", fallback(g.mine["org"]), "")
	g.want(403, g.member, "a member reads it", "GET", fallback(g.mine["org"]), "")
	g.want(403, tenantOwner, "another organization's owner reads it", "GET", fallback(tenant["org"]), "")
}

// An agent makes no admin agent and no key of one, by any way round: a key in
// the wrong hands cannot make another that outlives it.
func TestAnAgentGivesNoAgentAdmin(t *testing.T) {
	g := newScopeRig(t)
	robot := g.join("robot", db.RoleAdmin, db.UserAgent)
	plain := g.join("plain", db.RoleMember, db.UserAgent)
	org := "/api/v1/orgs/" + g.mine["org"]
	key := func(agent uuid.UUID) string { return org + "/agents/" + agent.String() + "/tokens" }
	role := org + "/members/" + plain.String()

	g.want(403, robot, "an agent creates an admin agent", "POST", org+"/agents", `{"name":"boss","role":"admin"}`)
	g.want(403, robot, "an agent makes itself another key", "POST", key(robot), `{"name":"spare"}`)
	g.want(403, robot, "an agent makes another agent admin", "PATCH", role, `{"role":"admin"}`)

	g.want(403, robot, "an agent creates a member agent", "POST", org+"/agents", `{"name":"helper","role":"member"}`)
	g.want(403, robot, "an agent gives a member agent a key", "POST", key(plain), `{"name":"ci"}`)
	// Nor a person admin: their account would outlive the key.
	g.want(403, robot, "an agent makes a person admin", "PATCH", org+"/members/"+g.member.String(), `{"role":"admin"}`)
	newcomer := db.User{Username: "newcomer", Email: "newcomer@example.test"}
	must(t, g.database.Create(&newcomer).Error)
	g.want(403, robot, "an agent adds a person as admin", "POST", org+"/members", `{"email":"newcomer@example.test","role":"admin"}`)
	g.want(403, robot, "an agent invites an admin", "POST", org+"/invitations", `{"email":"boss@example.test","role":"admin"}`)
	g.want(403, robot, "an agent invites a member", "POST", org+"/invitations", `{"email":"helper@example.test","role":"member"}`)
	if got, _ := g.do(g.owner, middleware.CredentialOAuth, "PATCH", org+"/members/"+g.member.String(), `{"role":"admin"}`); got != 403 {
		t.Errorf("a person's assistant, through MCP, makes someone admin: %d, want 403", got)
	}
	if got, _ := g.do(g.owner, middleware.CredentialCLI, "PATCH", org+"/members/"+g.member.String(), `{"role":"member"}`); got != 204 {
		t.Errorf("a person's CLI sets a role: %d, want 204", got)
	}
	g.want(403, robot, "an agent adds a person as member", "POST", org+"/members", `{"email":"newcomer@example.test","role":"member"}`)
	g.want(204, g.owner, "a person makes a person admin", "PATCH", org+"/members/"+g.member.String(), `{"role":"admin"}`)
	g.want(204, g.owner, "and a member again", "PATCH", org+"/members/"+g.member.String(), `{"role":"member"}`)

	grant := func(to uuid.UUID) string { return org + "/members/" + to.String() + "/permissions" }
	update := `{"resource_type":"project","resource_id":"` + g.mine["project"] + `","action":"update"}`
	g.want(403, robot, "an agent gives another agent rights", "POST", grant(plain), update)
	g.want(403, robot, "an agent gives a person rights", "POST", grant(g.member), update)
	g.want(204, g.owner, "a person gives an agent rights", "POST", grant(plain), update)

	// An agent whose organization cannot be told is refused, not taken for a person.
	twice := g.join("twice", db.RoleMember, db.UserAgent)
	must(t, g.database.Create(&db.OrganizationMember{OrganizationID: g.other().id("orgs"), UserID: twice, Role: db.RoleMember}).Error)
	g.want(403, robot, "an agent makes an agent of two organizations admin", "PATCH", org+"/members/"+twice.String(), `{"role":"admin"}`)

	g.want(204, robot, "an agent makes another agent a member again", "PATCH", role, `{"role":"member"}`)

	g.want(201, g.owner, "a person creates an admin agent", "POST", org+"/agents", `{"name":"boss","role":"admin"}`)
	g.want(201, g.owner, "a person gives an admin agent a key", "POST", key(robot), `{"name":"spare"}`)
	g.want(204, g.owner, "a person makes an agent admin", "PATCH", role, `{"role":"admin"}`)
}

// The sweep cannot judge this one: its plain call fails there, on a cluster
// that does not answer.
func TestAServicePullsWithItsOwnOrganizationsRegistry(t *testing.T) {
	g := newScopeRig(t)
	other := g.other()
	g.want(404, g.owner, "another organization's registry", "PATCH", g.project+"/services/"+g.mine["service"],
		`{"pull_registry_integration_id":"`+other[norm("registry-integrations")]+`"}`)
	var app db.Service
	must(t, g.database.First(&app, "id = ?", g.mine.id("services")).Error)
	if app.PullRegistryIntegrationID != nil {
		t.Errorf("it was kept: %s", app.PullRegistryIntegrationID)
	}
}

// A TCP port to another organization's machine is not found either.
func TestATCPPortLeadsToTheOrganizationsOwnNodes(t *testing.T) {
	g := newScopeRig(t)
	body := func(node string) string {
		return `{"zone":"mesh","gateway_port":21100,"node_id":"` + node + `","node_port":8080}`
	}
	g.want(404, g.owner, "another organization's node", "POST", g.project+"/tcp-routes", body(g.other()["node"]))
	g.want(404, g.owner, "a node that exists nowhere", "POST", g.project+"/tcp-routes", body(uuid.NewString()))
}

// A terminal is opened with a ticket, read in its handler: until then the
// caller is no one, and is told nothing about the ids in the address.
func TestATerminalTellsNoOneWhatItsAddressNames(t *testing.T) {
	g := newScopeRig(t)
	svcs, r := g.svc, g.router
	node := func(id string) string { return "/api/v1/orgs/" + g.mine["org"] + "/nodes/" + id + "/terminal" }
	pod := func(svc string) string { return g.project + "/services/" + svc + "/pods/p/terminal" }
	open := func(path, ticket string) int {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", path+"?ticket="+ticket, nil))
		return rec.Code
	}
	for _, path := range []string{node(g.mine["node"]), node(g.other()["node"]), node(uuid.NewString()), pod(g.mine["service"]), pod(g.theirs["service"])} {
		if code := open(path, ""); code != http.StatusUnauthorized {
			t.Errorf("no ticket, %s: %d, want 401", path, code)
		}
	}
	for path, target := range map[string]uuid.UUID{node(g.other()["node"]): g.other().id("node"), pod(g.theirs["service"]): g.mine.id("projects")} {
		ticket, _, err := svcs.Tickets.Mint(g.owner, target)
		must(t, err)
		if code := open(path, ticket); code != http.StatusNotFound {
			t.Errorf("the owner's ticket, %s: %d, want 404", path, code)
		}
	}
	// A ticket opens only what it was made for: one for a staging level, which
	// asks nothing, is no way into production or onto a machine.
	for _, path := range []string{node(g.mine["node"]), pod(g.mine["service"])} {
		ticket, _, err := svcs.Tickets.Mint(g.owner, g.mine.id("level_id"))
		must(t, err)
		if code := open(path, ticket); code != http.StatusUnauthorized {
			t.Errorf("a ticket for something else, %s: %d, want 401", path, code)
		}
	}
}

// What a request names in its body of another organization is not found, as
// what exists nowhere: a node, a storage, a level, a service, a project.
func TestABodyNamingAnotherOrganizationFindsNothing(t *testing.T) {
	g := newScopeRig(t)
	stranger := seedProject(t, g.database, g.other(), "stranger")
	volume := g.project + "/volumes/" + g.mine["volume"]
	service := g.project + "/services/" + g.mine["service"]
	for _, id := range []func(key string) string{func(key string) string { return stranger.id(key).String() }, func(string) string { return uuid.NewString() }} {
		g.want(404, g.owner, "a volume on a node", "POST", g.project+"/volumes", `{"name":"v`+id("node")[:4]+`","storage_gb":1,"node_id":"`+id("node")+`"}`)
		g.want(404, g.owner, "a volume moved to a node", "PUT", volume+"/node", `{"node_id":"`+id("node")+`"}`)
		g.want(404, g.owner, "a volume backed up to a storage", "PUT", volume+"/backup", `{"storage_integration_id":"`+id(norm("storage-integrations"))+`","schedule":"0 3 * * *","retention_days":7}`)
		g.want(404, g.owner, "a volume mounted in a service", "POST", volume+"/mounts", `{"service_id":"`+id("service")+`","mount_path":"/data"}`)
		g.want(404, g.owner, "a service copied to a level", "POST", service+"/copy-to-level", `{"level_id":"`+id("level_id")+`"}`)
		g.want(404, g.owner, "a service brought down to a level", "POST", service+"/bring-down", `{"level_id":"`+id("level_id")+`"}`)
		g.want(404, g.owner, "a GitHub connection for a project", "POST", "/api/v1/orgs/"+g.mine["org"]+"/git-integrations/github", `{"project_id":"`+id("projects")+`"}`)
	}
}

// A ticket opens a terminal of its holder's organizations only, and tells
// someone of another nothing about the ids it names.
func TestATerminalTellsAStrangerNothing(t *testing.T) {
	g := newScopeRig(t)
	svcs, r := g.svc, g.router
	stranger := g.other().id("members")
	nowhere := uuid.New()
	for path, target := range map[string]uuid.UUID{
		"/api/v1/orgs/" + g.mine["org"] + "/nodes/" + g.mine["node"] + "/terminal":   g.mine.id("node"),
		"/api/v1/orgs/" + g.mine["org"] + "/nodes/" + nowhere.String() + "/terminal": nowhere,
		g.project + "/services/" + g.mine["service"] + "/pods/p/terminal":            g.mine.id("projects"),
		g.project + "/services/" + uuid.NewString() + "/pods/p/terminal":             g.mine.id("projects"),
	} {
		ticket, _, err := svcs.Tickets.Mint(stranger, target)
		must(t, err)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", path+"?ticket="+ticket, nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("another organization's ticket, %s: %d, want 403", path, rec.Code)
		}
	}
}

// A call from outside names an id with a secret: the answer for an id that
// exists and one that does not is the same, so a wrong secret learns nothing.
func TestACallFromOutsideTellsNothingOfTheIdItNames(t *testing.T) {
	g := newScopeRig(t)
	answer := func(method, path, body string) string {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		g.router.ServeHTTP(rec, req)
		return fmt.Sprintf("%d %s", rec.Code, rec.Body.String())
	}
	conn := db.GitIntegration{OrganizationID: g.mine.id("orgs"), Provider: "github", Name: "gh", GHWebhookSecret: "s", WebhookSecret: "s"}
	must(t, g.database.Create(&conn).Error)
	must(t, g.database.Model(&db.BuildConfig{}).Where("service_id = ?", g.mine.id("services")).Update("deploy_token", db.EncryptedString("right")).Error)
	gitea := db.GitIntegration{OrganizationID: g.mine.id("orgs"), Provider: "gitea", Name: "gitea", WebhookSecret: "s"}
	must(t, g.database.Create(&gitea).Error)
	// One with no secret says so: its id is already known to whoever has its
	// URL, and its operator has to learn to reconnect it.
	bare := db.GitIntegration{OrganizationID: g.mine.id("orgs"), Provider: "gitea", Name: "bare"}
	must(t, g.database.Create(&bare).Error)
	if got := answer("POST", "/api/v1/webhooks/git/gitea/"+bare.ID.String(), `{}`); !strings.Contains(got, "reconnect it") {
		t.Errorf("a delivery to a connection with no secret: %q", got)
	}
	theirs := db.NodeRegistrationToken{OrganizationID: g.other().id("orgs"), Token: "mreg-theirs"}
	must(t, g.database.Create(&theirs).Error)
	node, nowhere := g.mine.id("nodes").String(), uuid.NewString()
	for _, c := range []struct{ what, method, path, body string }{
		{"a GitHub delivery", "POST", "/api/v1/webhooks/github/%s", `{}`},
		{"a git delivery", "POST", "/api/v1/webhooks/git/gitea/%s", `{}`},
		{"a deploy call", "POST", "/api/v1/webhooks/deploy/%s?token=wrong", ``},
		{"a node leaving with a secret", "DELETE", "/api/v1/nodes/self-deregister", `{"node_id":"%s","node_secret":"wrong"}`},
		{"a node leaving with another organization's token", "DELETE", "/api/v1/nodes/self-deregister", `{"node_id":"%s","token":"mreg-theirs"}`},
		{"a node leaving with nothing", "DELETE", "/api/v1/nodes/self-deregister", `{"node_id":"%s"}`},
		{"a git delivery wrongly signed", "POST", "/api/v1/webhooks/git/gitea/%s", `{}`},
	} {
		known, unknown := conn.ID.String(), nowhere
		if strings.Contains(c.what, "wrongly signed") {
			known = gitea.ID.String()
		} else if strings.Contains(c.path, "deploy") {
			known = g.mine.id("services").String()
		} else if c.method == "DELETE" {
			known = node
		}
		fill := func(id string) string {
			if strings.Contains(c.path, "%s") {
				return answer(c.method, fmt.Sprintf(c.path, id), c.body)
			}
			return answer(c.method, c.path, fmt.Sprintf(c.body, id))
		}
		if a, b := fill(known), fill(unknown); a != b || a[0] == '2' {
			t.Errorf("%s: %q for one that exists, %q for none", c.what, a, b)
		}
	}
}
