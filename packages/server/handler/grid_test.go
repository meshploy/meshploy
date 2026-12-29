package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
)

// Every cell of the grid, through the real routes: what each persona may do,
// from the console or the CLI, with an agent's key, and as an application. The
// members were granted everything on the project, so what stops them is the grid.
func TestTheGrid(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	owner, admin, member := f.person(t, "owner", db.RoleOwner), f.person(t, "admin", db.RoleAdmin), f.person(t, "member", db.RoleMember)
	adminBot, memberBot := f.agent(t, "admin-bot", db.RoleAdmin), f.agent(t, "member-bot", db.RoleMember)
	prod := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop"}
	must(t, f.database.Create(&prod).Error)
	staging := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop-staging", ParentProjectID: &prod.ID, EnvLevel: 1}
	must(t, f.database.Create(&staging).Error)
	storage := db.StorageIntegration{OrganizationID: f.org.ID, Name: "s3", Provider: db.StorageS3, Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"}
	must(t, f.database.Create(&storage).Error)
	for _, who := range []uuid.UUID{member, memberBot} {
		for _, a := range []db.ResourceAction{db.ActionView, db.ActionDeploy, db.ActionCreate, db.ActionUpdate, db.ActionDelete} {
			must(t, f.database.Create(&db.ResourcePermission{OrganizationID: f.org.ID, UserID: who, ResourceType: db.ResourceProject, ResourceID: prod.ID, Action: a}).Error)
		}
	}

	org := "/api/v1/orgs/" + f.org.ID.String()
	at := func(p db.Project) string { return org + "/projects/" + p.ID.String() }
	service := func(p db.Project, kind db.ServiceType) string {
		s := db.Service{ProjectID: p.ID, Name: "s" + uuid.NewString()[:8], Type: kind}
		must(t, f.database.Create(&s).Error)
		return at(p) + "/services/" + s.ID.String()
	}
	volume := func(p db.Project) string {
		name := "v" + uuid.NewString()[:8]
		v := db.Volume{ProjectID: p.ID, Name: name, Slug: name, StorageGB: 1}
		must(t, f.database.Create(&v).Error)
		must(t, f.database.Create(&db.VolumeBackupConfig{VolumeID: v.ID, StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", RetentionDays: 30, Enabled: true}).Error)
		return at(p) + "/volumes/" + v.ID.String()
	}
	stack := func(p db.Project) string {
		s := db.Stack{ProjectID: p.ID, Name: "k" + uuid.NewString()[:8], Spec: "services: {}"}
		must(t, f.database.Create(&s).Error)
		return at(p) + "/stacks/" + s.ID.String()
	}
	someone := func(role db.MemberRole) string { return f.person(t, "p"+uuid.NewString()[:8], role).String() }
	machine := func() string {
		n := db.Node{OrganizationID: f.org.ID, Name: "n" + uuid.NewString()[:8], K3sRole: db.K3sRoleAgent}
		must(t, f.database.Create(&n).Error)
		return org + "/nodes/" + n.ID.String()
	}
	grant := func(to string) string { return org + "/members/" + to + "/permissions" }
	name := func() map[string]any { return map[string]any{"name": "n" + uuid.NewString()[:8]} }
	shorter := map[string]any{"storage_integration_id": storage.ID, "schedule": "0 2 * * *", "retention_days": 1}
	viewShop := map[string]any{"resource_type": "project", "resource_id": prod.ID, "action": "view"}
	write := map[string]any{"query": "DROP TABLE t", "read_only": false}

	// yes: let through; ask: once confirmed; no: refused, whatever they confirm.
	const yes, ask, no = "yes", "ask", "no"
	columns := []string{"owner", "admin", "member", "admin agent's key", "member agent's key",
		"app as owner", "app as admin", "app as member", "app as admin agent", "app as member agent"}
	as := []func() context.Context{
		func() context.Context { return f.session(t, owner, time.Hour) },
		func() context.Context { return f.session(t, admin, time.Hour) },
		func() context.Context { return f.session(t, member, time.Hour) },
		func() context.Context { return as(adminBot, middleware.CredentialAgent) },
		func() context.Context { return as(memberBot, middleware.CredentialAgent) },
		func() context.Context { return as(owner, middleware.CredentialOAuth) },
		func() context.Context { return as(admin, middleware.CredentialOAuth) },
		func() context.Context { return as(member, middleware.CredentialOAuth) },
		func() context.Context { return as(adminBot, middleware.CredentialOAuth) },
		func() context.Context { return as(memberBot, middleware.CredentialOAuth) },
	}
	all := func(v string) []string { return slices.Repeat([]string{v}, len(columns)) }
	admins := []string{yes, yes, no, yes, no, yes, yes, no, yes, no}
	withRight := []string{ask, ask, ask, no, no, no, no, no, no, no}
	notApps := []string{yes, yes, yes, yes, yes, no, no, no, no, no}
	adminPeople := []string{yes, yes, no, no, no, no, no, no, no, no}
	adminsConfirm := []string{ask, ask, no, no, no, no, no, no, no, no}
	ownerConfirms := []string{ask, no, no, no, no, no, no, no, no, no}

	for _, row := range []struct {
		name, method string
		path         func() string
		body         func() map[string]any
		want         []string
	}{
		{"see production", "GET", func() string { return at(prod) }, nil, all(yes)},
		{"add to production", "POST", func() string { return at(prod) + "/variable-groups" }, name, all(yes)},
		{"delete an app", "DELETE", func() string { return service(prod, db.ServiceTypeApplication) }, nil, all(yes)},

		{"delete a volume below production", "DELETE", func() string { return volume(staging) }, nil, all(yes)},
		{"wipe a database below production", "POST", func() string { return service(staging, db.ServiceTypeDatabase) + "/reset" }, nil, all(yes)},
		{"cut back a volume's backups below production", "DELETE", func() string { return volume(staging) + "/backup" }, nil, all(yes)},
		{"write to a database below production", "POST", func() string { return service(staging, db.ServiceTypeDatabase) + "/db/query" }, func() map[string]any { return write }, notApps},
		{"open a terminal below production", "POST", func() string { return "/api/v1/terminal/ticket" }, func() map[string]any { return map[string]any{"project_id": staging.ID} }, notApps},

		{"delete a volume", "DELETE", func() string { return volume(prod) }, nil, withRight},
		{"delete a database", "DELETE", func() string { return service(prod, db.ServiceTypeDatabase) }, nil, withRight},
		{"wipe a database", "POST", func() string { return service(prod, db.ServiceTypeDatabase) + "/reset" }, nil, withRight},
		{"destroy a stack with its volumes", "POST", func() string { return stack(prod) + "/destroy" }, func() map[string]any { return map[string]any{"delete_volumes": true, "delete_routes": false} }, withRight},
		{"write to a database", "POST", func() string { return service(prod, db.ServiceTypeDatabase) + "/db/query" }, func() map[string]any { return write }, withRight},
		{"stop a volume's backups", "DELETE", func() string { return volume(prod) + "/backup" }, nil, withRight},
		{"keep a volume's backups for fewer days", "PUT", func() string { return volume(prod) + "/backup" }, func() map[string]any { return shorter }, withRight},
		{"open a terminal", "POST", func() string { return "/api/v1/terminal/ticket" }, func() map[string]any { return map[string]any{"project_id": prod.ID} }, withRight},
		{"delete a project", "DELETE", func() string {
			p := db.Project{OrganizationID: f.org.ID, Name: "p", Slug: "p" + uuid.NewString()[:8]}
			must(t, f.database.Create(&p).Error)
			return at(p)
		}, nil, adminsConfirm}, // the members were given nothing on it

		{"create a project", "POST", func() string { return org + "/projects" }, func() map[string]any { n := name(); n["slug"] = n["name"]; return n }, admins},
		{"add a machine", "POST", func() string { return org + "/node-provisioning-tokens" }, func() map[string]any { return map[string]any{"label": "m"} }, []string{yes, yes, no, yes, no, no, no, no, no, no}},
		{"remove a machine", "DELETE", machine, nil, []string{yes, yes, no, yes, no, no, no, no, no, no}},

		{"invite a member", "POST", func() string { return org + "/invitations" }, func() map[string]any {
			return map[string]any{"email": uuid.NewString() + "@example.test", "role": "member"}
		}, adminPeople},
		{"make a member agent", "POST", func() string { return org + "/agents" }, func() map[string]any { n := name(); n["role"] = "member"; return n }, adminPeople},
		{"give a member agent a key", "POST", func() string { return org + "/agents/" + memberBot.String() + "/tokens" }, name, adminPeople},
		{"give an admin agent a key", "POST", func() string { return org + "/agents/" + adminBot.String() + "/tokens" }, name, adminsConfirm},
		{"grant a member a right", "POST", func() string { return grant(someone(db.RoleMember)) }, func() map[string]any { return viewShop }, adminPeople},
		{"open the network to someone", "PUT", func() string { return org + "/mesh/reach" }, func() map[string]any {
			return map[string]any{"user_id": member, "resource_type": "project", "resource_id": prod.ID, "reach": true}
		}, adminPeople},
		{"give a machine to someone", "PUT", func() string { return machine() + "/owner" }, func() map[string]any { return map[string]any{"owner_id": member} }, adminPeople},
		{"open a terminal on a machine", "POST", func() string { return "/api/v1/terminal/ticket" }, func() map[string]any { return map[string]any{"node_id": uuid.NewString()} },
			[]string{ask, ask, ask, no, no, no, no, no, no, no}}, // a member is refused when it opens: TestNodeTerminal*
		{"remove a member", "DELETE", func() string { return org + "/members/" + someone(db.RoleMember) }, nil, adminsConfirm},
		{"invite an admin", "POST", func() string { return org + "/invitations" }, func() map[string]any {
			return map[string]any{"email": uuid.NewString() + "@example.test", "role": "admin"}
		}, adminsConfirm},
		{"grant an agent a right", "POST", func() string { return grant(memberBot.String()) }, func() map[string]any { return viewShop }, adminsConfirm},
		{"remove where backups go", "DELETE", func() string { return org + "/storage-integrations/" + storage.ID.String() }, nil, adminsConfirm},

		{"remove an admin", "DELETE", func() string { return org + "/members/" + someone(db.RoleAdmin) }, nil, ownerConfirms},
		{"delete the workspace", "DELETE", func() string { return org }, nil, ownerConfirms},
		{"restore the system database", "POST", func() string { return org + "/system-backup/restore" }, func() map[string]any { return map[string]any{"key": "x"} }, ownerConfirms},
	} {
		for i, who := range columns {
			args := []any{}
			path := row.path()
			if row.body != nil {
				args = append(args, row.body())
			}
			resp := f.api.DoCtx(as[i](), row.method, path, args...).Result()
			got := yes
			if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
				got = no
				if problemTitle(t, resp) == ReauthRequiredTitle {
					got = ask
				}
			} else if resp.StatusCode == http.StatusUnprocessableEntity && row.name != "wipe a database below production" && row.name != "write to a database below production" {
				t.Errorf("%s, as %s: 422, the test's own request is wrong", row.name, who)
			}
			if got != row.want[i] {
				t.Errorf("%s, as %s: %s (%d), want %s", row.name, who, got, resp.StatusCode, row.want[i])
			}
		}
	}

	// The console shows the grid the server applies.
	var shown []GridRule
	must(t, json.NewDecoder(f.api.GetCtx(as[2](), "/api/v1/access-grid").Result().Body).Decode(&shown))
	if len(shown) != len(grid) {
		t.Errorf("%d rules shown, want %d", len(shown), len(grid))
	}
}

// An invitation's link makes an account with its role: whoever may not invite
// is not shown it, or an agent's key could make itself a person admin.
func TestAnInvitationsLinkIsShownToWhoMayInvite(t *testing.T) {
	f := newReauthFixture(t)
	admin, bot := f.person(t, "admin", db.RoleAdmin), f.agent(t, "bot", db.RoleAdmin)
	invitation := db.OrgInvitation{OrgID: f.org.ID, Email: "new@example.test", Role: db.RoleAdmin, Token: "link", InvitedBy: admin, ExpiresAt: time.Now().Add(time.Hour)}
	must(t, f.database.Create(&invitation).Error)
	for who, c := range map[string]struct {
		ctx  context.Context
		want string
	}{
		"an admin, in the console":     {f.session(t, admin, time.Hour), "link"},
		"an admin agent's key":         {as(bot, middleware.CredentialAgent), ""},
		"an application, as the admin": {as(admin, middleware.CredentialOAuth), ""},
	} {
		var listed []InvitationDTO
		must(t, json.NewDecoder(f.api.GetCtx(c.ctx, "/api/v1/orgs/"+f.org.ID.String()+"/invitations").Result().Body).Decode(&listed))
		if len(listed) != 1 || listed[0].Token != c.want {
			t.Errorf("%s: %+v, want the invitation with token %q", who, listed, c.want)
		}
	}
}

// Erasing data takes delete: deploy, which a CI has, or update is not enough,
// below production either.
func TestErasingDataTakesDelete(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	ci := f.agent(t, "ci", db.RoleMember)
	prod := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop"}
	must(t, f.database.Create(&prod).Error)
	staging := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop-staging", ParentProjectID: &prod.ID, EnvLevel: 1}
	must(t, f.database.Create(&staging).Error)
	pg := db.Service{ProjectID: staging.ID, Name: "pg", Type: db.ServiceTypeDatabase}
	must(t, f.database.Create(&pg).Error)
	storage := db.StorageIntegration{OrganizationID: f.org.ID, Name: "s3", Provider: db.StorageS3, Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"}
	must(t, f.database.Create(&storage).Error)
	backups := db.BackupConfig{ServiceID: pg.ID, StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", RetentionDays: 7}
	must(t, f.database.Create(&backups).Error)
	stack := db.Stack{ProjectID: staging.ID, Name: "app", Spec: "services: {}"}
	must(t, f.database.Create(&stack).Error)
	grant := func(a db.ResourceAction) {
		must(t, f.database.Create(&db.ResourcePermission{OrganizationID: f.org.ID, UserID: ci, ResourceType: db.ResourceProject, ResourceID: prod.ID, Action: a}).Error)
	}
	at := "/api/v1/orgs/" + f.org.ID.String() + "/projects/" + staging.ID.String()
	calls := map[string]map[string]any{
		at + "/services/" + pg.ID.String() + "/reset":                                       {},
		at + "/services/" + pg.ID.String() + "/backups/" + backups.ID.String() + "/restore": {"key": "x"},
		at + "/stacks/" + stack.ID.String() + "/destroy":                                    {"delete_volumes": false, "delete_routes": false},
	}
	for _, a := range []db.ResourceAction{db.ActionView, db.ActionDeploy, db.ActionCreate, db.ActionUpdate} {
		grant(a)
	}
	for path, body := range calls {
		if code := f.api.PostCtx(as(ci, middleware.CredentialAgent), path, body).Code; code != http.StatusForbidden {
			t.Errorf("without delete, %s: %d, want 403", path, code)
		}
	}
	grant(db.ActionDelete)
	for path, body := range calls {
		if code := f.api.PostCtx(as(ci, middleware.CredentialAgent), path, body).Code; code == http.StatusForbidden {
			t.Errorf("with delete, %s: 403", path)
		}
	}
}
