package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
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

type reauthFixture struct {
	database *gorm.DB
	api      humatest.TestAPI
	org      db.Organization
	svc      *service.Services
	h        *Handler
}

func newReauthFixture(t *testing.T) *reauthFixture {
	database := newAuthzTestDB(t)
	cfg := &config.Config{JWTSecret: "test-secret"}
	_, api := humatest.New(t)
	svc := service.New(database, cfg)
	h := New(cfg, svc)
	api.UseMiddleware(h.tellConfirmed)
	h.registerOrgRoutes(api)
	h.registerReauthRoutes(api)
	h.registerAgentRoutes(api)
	org := db.Organization{Name: "Home", Slug: "home"}
	must(t, database.Create(&org).Error)
	return &reauthFixture{database: database, api: api, org: org, svc: svc, h: h}
}

// totpSecret is every test person's authenticator, and "password123" their password.
const totpSecret = "JBSWY3DPEHPK3PXP"

func (f *reauthFixture) person(t *testing.T, name string, role db.MemberRole) uuid.UUID {
	hash, err := bcrypt.GenerateFromPassword([]byte("password123"), bcrypt.MinCost)
	must(t, err)
	user := db.User{Username: name, Email: name + "@example.test", Password: string(hash), TOTPSecret: totpSecret, TOTPEnabled: true}
	must(t, f.database.Create(&user).Error)
	must(t, f.database.Create(&db.OrganizationMember{OrganizationID: f.org.ID, UserID: user.ID, Role: role}).Error)
	return user.ID
}

// session is a console sign-in of userID started ago.
func (f *reauthFixture) session(t *testing.T, userID uuid.UUID, ago time.Duration) context.Context {
	return withSession(t, f.database, as(userID, middleware.CredentialSession), userID, ago)
}

// withSession is ctx coming through a console session userID started ago.
func withSession(t *testing.T, database *gorm.DB, ctx context.Context, userID uuid.UUID, ago time.Duration) context.Context {
	t.Helper()
	row := db.ConsoleSession{UserID: userID, LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	row.ID = uuid.New()
	row.CreatedAt = time.Now().Add(-ago)
	must(t, database.Create(&row).Error)
	return middleware.ContextWithSession(ctx, row.ID)
}

func (f *reauthFixture) agent(t *testing.T, name string, role db.MemberRole) uuid.UUID {
	agent := db.User{Username: name, Kind: db.UserAgent}
	must(t, f.database.Create(&agent).Error)
	must(t, f.database.Create(&db.OrganizationMember{OrganizationID: f.org.ID, UserID: agent.ID, Role: role}).Error)
	return agent.ID
}

func as(principal uuid.UUID, c middleware.Credential) context.Context {
	return middleware.ContextWithCredential(middleware.ContextWithUser(context.Background(), principal), c)
}

func problemTitle(t *testing.T, resp *http.Response) string {
	var p struct{ Title string }
	_ = json.NewDecoder(resp.Body).Decode(&p)
	return p.Title
}

func TestAnAccountSignedInByLinkIsToldToOpenItAgain(t *testing.T) {
	f := newReauthFixture(t)
	linked := db.User{Username: "linked", Email: "linked@example.test"}
	must(t, f.database.Create(&linked).Error)
	resp := f.api.PostCtx(f.session(t, linked.ID, time.Hour), "/api/v1/me/reauth", map[string]any{"password": "x"})
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "open the console again from your link") {
		t.Fatalf("%d %s, want to be told to open the console again from a link", resp.Code, resp.Body.String())
	}
}

// A CLI token is confirmed on its own: opening the console again does nothing
// for it.
func TestAnAccountSignedInByLinkIsSentFromTheCLIToTheConsole(t *testing.T) {
	f := newReauthFixture(t)
	linked := db.User{Username: "linked", Email: "linked@example.test"}
	must(t, f.database.Create(&linked).Error)
	resp := f.api.PostCtx(f.cli(t, linked.ID), "/api/v1/me/reauth", map[string]any{"password": "x"})
	if resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "do this in the console") {
		t.Fatalf("%d %s, want to be sent to the console", resp.Code, resp.Body.String())
	}
}

// cli is a call through a CLI token of userID's.
func (f *reauthFixture) cli(t *testing.T, userID uuid.UUID) context.Context {
	start, err := f.svc.CLILogins.Start(context.Background(), "laptop", "")
	must(t, err)
	must(t, f.svc.CLILogins.Decide(context.Background(), start.UserCode, userID, true))
	poll, err := f.svc.CLILogins.Poll(context.Background(), start.DeviceCode)
	must(t, err)
	return middleware.ContextWithCLIToken(as(userID, middleware.CredentialCLI), poll.Token)
}

// Confirming lets the action through, on what it was confirmed on: with the
// code of someone who uses two-factor, never their password.
func TestConfirmingLetsTheActionThrough(t *testing.T) {
	for name, open := range map[string]func(*reauthFixture, uuid.UUID) context.Context{
		"an old console session": func(f *reauthFixture, u uuid.UUID) context.Context { return f.session(t, u, time.Hour) },
		"a CLI token":            func(f *reauthFixture, u uuid.UUID) context.Context { return f.cli(t, u) },
	} {
		f := newReauthFixture(t)
		owner := f.person(t, "owner", db.RoleOwner)
		ctx, path := open(f, owner), "/api/v1/orgs/"+f.org.ID.String()
		if resp := f.api.DeleteCtx(ctx, path).Result(); problemTitle(t, resp) != ReauthRequiredTitle {
			t.Errorf("%s, unconfirmed: %d, want 403 %q", name, resp.StatusCode, ReauthRequiredTitle)
		}
		if code := f.api.PostCtx(ctx, "/api/v1/me/reauth", map[string]any{"password": "password123"}).Code; code != http.StatusUnprocessableEntity {
			t.Errorf("%s: the password of someone who uses two-factor: %d, want 422", name, code)
		}
		code, err := totp.GenerateCode(totpSecret, time.Now())
		must(t, err)
		if got := f.api.PostCtx(ctx, "/api/v1/me/reauth", map[string]any{"code": code}).Code; got != http.StatusNoContent {
			t.Errorf("%s: a good code: %d, want 204", name, got)
		}
		if got := f.api.DeleteCtx(ctx, path).Code; got != http.StatusNoContent {
			t.Errorf("%s, confirmed: %d, want 204", name, got)
		}
	}
}

func TestDeletingTheOrganisationAsksTheOwnerToConfirm(t *testing.T) {
	f := newReauthFixture(t)
	owner := f.person(t, "owner", db.RoleOwner)
	path := "/api/v1/orgs/" + f.org.ID.String()
	resp := f.api.DeleteCtx(f.session(t, owner, 20*time.Minute), path).Result()
	if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
		t.Fatalf("an old, unconfirmed sign-in: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}
	if code := f.api.DeleteCtx(f.session(t, owner, time.Minute), path).Code; code != http.StatusNoContent {
		t.Fatalf("a sign-in made a minute ago: %d, want 204", code)
	}
}

// Neither an agent nor an assistant acting as a person can confirm: both are
// refused, with nothing that asks them to.
func TestOnlyAPersonCanConfirm(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	project := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop"}
	must(t, f.database.Create(&project).Error)
	owner := f.person(t, "owner", db.RoleOwner)
	_, err := f.svc.Auth.SignInForApp(context.Background(), owner, service.Client{UserAgent: "app"}, "secret")
	must(t, err)
	var appSession db.ConsoleSession
	must(t, f.database.Where("user_id = ?", owner).First(&appSession).Error)
	for name, ctx := range map[string]context.Context{
		"an agent":                          as(f.agent(t, "bot", db.RoleAdmin), middleware.CredentialAgent),
		"an assistant acting as the person": as(owner, middleware.CredentialOAuth),
		"an app of Meshploy Cloud":          middleware.ContextWithSession(as(owner, middleware.CredentialSession), appSession.ID),
	} {
		resp := f.api.DeleteCtx(ctx, "/api/v1/orgs/"+f.org.ID.String()+"/projects/"+project.ID.String()).Result()
		if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) == ReauthRequiredTitle {
			t.Errorf("%s: %d, want a 403 that confirming cannot answer", name, resp.StatusCode)
		}
	}
	if code := f.api.PostCtx(as(f.agent(t, "other-bot", db.RoleAdmin), middleware.CredentialAgent), "/api/v1/me/reauth", map[string]any{"password": "x"}).Code; code != http.StatusForbidden {
		t.Errorf("an agent confirming: %d, want 403", code)
	}
}

// What gives someone more power, or loses data for good, asks to confirm too.
func TestEscalatingOrLosingDataAsksToConfirm(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	owner := f.person(t, "owner", db.RoleOwner)
	bob := f.person(t, "bob", db.RoleMember)
	adminBot := f.agent(t, "deployer", db.RoleAdmin)
	project := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop"}
	must(t, f.database.Create(&project).Error)
	database := db.Service{ProjectID: project.ID, Name: "pg", Type: db.ServiceTypeDatabase}
	must(t, f.database.Create(&database).Error)
	stack := db.Stack{ProjectID: project.ID, Name: "app"}
	must(t, f.database.Create(&stack).Error)
	volume := db.Volume{ProjectID: project.ID, Name: "data", StorageGB: 1}
	must(t, f.database.Create(&volume).Error)
	storage := db.StorageIntegration{OrganizationID: f.org.ID, Name: "s3", Provider: "s3", Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"}
	must(t, f.database.Create(&storage).Error)
	ran := time.Now()
	backup := db.BackupConfig{ServiceID: database.ID, StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", RetentionDays: 30, LastBackupAt: &ran}
	must(t, f.database.Create(&backup).Error)
	must(t, f.database.Create(&db.SystemBackupConfig{OrganizationID: f.org.ID, StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", RetentionDays: 60, Enabled: true, LastBackupAt: &ran}).Error)
	short := db.BackupConfig{ServiceID: database.ID, StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", RetentionDays: 7, PathPrefix: "short"}
	must(t, f.database.Create(&short).Error)
	systemBackup := func(days int) map[string]any {
		return map[string]any{"storage_integration_id": storage.ID, "schedule": "0 2 * * *", "retention_days": days}
	}
	pausedSystemBackup := systemBackup(60)
	pausedSystemBackup["enabled"] = false
	org, proj, svc := "/api/v1/orgs/"+f.org.ID.String(), "/projects/"+project.ID.String(), "/services/"+database.ID.String()

	type call struct {
		name, method, path string
		body               any
	}
	send := func(c call) *http.Response {
		args := []any{}
		if c.body != nil {
			args = append(args, c.body)
		}
		return f.api.DoCtx(f.session(t, owner, 20*time.Minute), c.method, c.path, args...).Result()
	}
	cases := []call{
		{"make a member an admin", "PATCH", org + "/members/" + bob.String(), map[string]any{"role": "admin"}},
		{"add someone straight in as an admin", "POST", org + "/members", map[string]any{"email": "carol@example.test", "role": "admin"}},
		{"create an admin agent", "POST", org + "/agents", map[string]any{"name": "root", "role": "admin"}},
		{"give an admin agent a key", "POST", org + "/agents/" + adminBot.String() + "/tokens", map[string]any{}},
		{"invite an admin", "POST", org + "/invitations", map[string]any{"email": "new@example.test", "role": "admin"}},
		{"stop enforcing the mesh policy", "PUT", org + "/mesh/enforced", map[string]any{"enforced": false}},
		{"wipe a database", "POST", org + proj + svc + "/reset", nil},
		{"restore a backup over a database", "POST", org + proj + svc + "/backups/" + backup.ID.String() + "/restore", map[string]any{"key": "x"}},
		{"write to a database", "POST", org + proj + svc + "/db/query", map[string]any{"query": "DROP TABLE t", "read_only": false}},
		{"keep a database's backups for less long", "PATCH", org + proj + svc + "/backups/" + backup.ID.String(), map[string]any{"retention_days": 1}},
		{"pause a database's backups", "PATCH", org + proj + svc + "/backups/" + backup.ID.String(), map[string]any{"enabled": false}},
		{"stop backing up a database", "DELETE", org + proj + svc + "/backups/" + backup.ID.String(), nil},
		{"add a backup that keeps for less long", "POST", org + proj + svc + "/backups", map[string]any{"storage_integration_id": storage.ID, "schedule": "0 2 * * *", "retention_days": 1}},
		{"point a short backup where another keeps longer", "PATCH", org + proj + svc + "/backups/" + short.ID.String(), map[string]any{"path_prefix": ""}},
		{"stop backing up the system", "DELETE", org + "/system-backup", nil},
		{"pause the system's backups", "PUT", org + "/system-backup", pausedSystemBackup},
		{"keep the system's backups for less long", "PUT", org + "/system-backup", systemBackup(1)},
		{"keep the system's backups for the default, less long", "PUT", org + "/system-backup", systemBackup(0)},
		{"remove an orphan with its data", "DELETE", org + "/cluster/orphans/shop/old?delete_data=true", nil},
		{"delete a database", "DELETE", org + proj + svc, nil},
		{"delete a volume", "DELETE", org + proj + "/volumes/" + volume.ID.String(), nil},
		{"delete a project", "DELETE", org + proj, nil},
		{"destroy a stack with its volumes", "POST", org + proj + "/stacks/" + stack.ID.String() + "/destroy", map[string]any{"delete_volumes": true, "delete_routes": false}},
		{"remove where backups go", "DELETE", org + "/storage-integrations/" + storage.ID.String(), nil},
		{"give the Dokploy migration its admin agent's key", "POST", "/api/v1/system/migrate/dokploy/credential", map[string]any{}},
		{"start the Dokploy migration, which makes that agent", "POST", "/api/v1/system/migrate/dokploy/prepare", map[string]any{}},
		{"restore the system database", "POST", org + "/system-backup/restore", map[string]any{"key": "x"}},
	}
	for _, c := range cases {
		resp := send(c)
		if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
			t.Errorf("%s from an old sign-in: %d, want 403 %q", c.name, resp.StatusCode, ReauthRequiredTitle)
		}
	}

	// A stack's databases go with it, whatever happens to its volumes.
	withDB := db.Stack{ProjectID: project.ID, Name: "with-db"}
	must(t, f.database.Create(&withDB).Error)
	must(t, f.database.Create(&db.Service{ProjectID: project.ID, StackID: &withDB.ID, Name: "stack-pg", Type: db.ServiceTypeDatabase}).Error)
	if resp := f.api.PostCtx(f.session(t, owner, 20*time.Minute), org+proj+"/stacks/"+withDB.ID.String()+"/destroy", map[string]any{"delete_volumes": false, "delete_routes": false}).Result(); problemTitle(t, resp) != ReauthRequiredTitle {
		t.Errorf("destroying a stack that has a database: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}

	// Nothing is asked for what is refused anyway.
	levelled := db.Project{OrganizationID: f.org.ID, Name: "blog", Slug: "blog"}
	must(t, f.database.Create(&levelled).Error)
	must(t, f.database.Create(&db.Project{OrganizationID: f.org.ID, Name: "blog", Slug: "blog-staging", ParentProjectID: &levelled.ID, EnvLevel: 1}).Error)
	if code := f.api.DeleteCtx(f.session(t, owner, 20*time.Minute), org+"/projects/"+levelled.ID.String()).Code; code != http.StatusConflict {
		t.Errorf("deleting a project that has levels: %d, want 409", code)
	}

	mounted := db.Volume{ProjectID: project.ID, Name: "mounted", Slug: "mounted", StorageGB: 1}
	must(t, f.database.Create(&mounted).Error)
	must(t, f.database.Create(&db.VolumeMount{VolumeID: mounted.ID, ServiceID: database.ID, MountPath: "/data"}).Error)
	if code := f.api.DeleteCtx(f.session(t, owner, 20*time.Minute), org+proj+"/volumes/"+mounted.ID.String()).Code; code != http.StatusBadRequest {
		t.Errorf("deleting a volume still attached: %d, want 400", code)
	}

	// Below production, data goes without asking: a staging or review level is made to be thrown away.
	staging := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop-staging", ParentProjectID: &project.ID, EnvLevel: 1}
	must(t, f.database.Create(&staging).Error)
	stagingDB := db.Service{ProjectID: staging.ID, Name: "pg", Type: db.ServiceTypeDatabase}
	must(t, f.database.Create(&stagingDB).Error)
	stagingStack := db.Stack{ProjectID: staging.ID, Name: "app"}
	must(t, f.database.Create(&stagingStack).Error)
	stagingVolume := db.Volume{ProjectID: staging.ID, Name: "data", Slug: "data-staging", StorageGB: 1}
	must(t, f.database.Create(&stagingVolume).Error)
	stagingBackup := db.BackupConfig{ServiceID: stagingDB.ID, StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", LastBackupAt: &ran}
	must(t, f.database.Create(&stagingBackup).Error)
	lvl, lsvc := "/projects/"+staging.ID.String(), "/services/"+stagingDB.ID.String()
	for _, c := range []call{
		{"write to a staging database", "POST", org + lvl + lsvc + "/db/query", map[string]any{"query": "DROP TABLE t", "read_only": false}},
		{"add a short backup in staging", "POST", org + lvl + lsvc + "/backups", map[string]any{"storage_integration_id": storage.ID, "schedule": "0 2 * * *", "retention_days": 1}},
		{"keep staging's backups for less long", "PATCH", org + lvl + lsvc + "/backups/" + stagingBackup.ID.String(), map[string]any{"retention_days": 1}},
		{"pause staging's backups", "PATCH", org + lvl + lsvc + "/backups/" + stagingBackup.ID.String(), map[string]any{"enabled": false}},
		{"remove a staging orphan with its data", "DELETE", org + "/cluster/orphans/shop-staging/old?delete_data=true", nil},
		{"wipe a staging database", "POST", org + lvl + lsvc + "/reset", nil},
		{"restore a backup in staging", "POST", org + lvl + lsvc + "/backups/" + stagingBackup.ID.String() + "/restore", map[string]any{"key": "x"}},
		{"delete a staging volume", "DELETE", org + lvl + "/volumes/" + stagingVolume.ID.String(), nil},
		{"stop backing up a staging database", "DELETE", org + lvl + lsvc + "/backups/" + stagingBackup.ID.String(), nil},
		{"delete a staging database", "DELETE", org + lvl + lsvc, nil},
		{"destroy a staging stack with its volumes", "POST", org + lvl + "/stacks/" + stagingStack.ID.String() + "/destroy", map[string]any{"delete_volumes": true, "delete_routes": false}},
		{"delete the staging level", "DELETE", org + lvl + "/environment", nil},
	} {
		if resp := send(c); problemTitle(t, resp) == ReauthRequiredTitle {
			t.Errorf("%s asked to confirm", c.name)
		}
	}

	// What gives no one more power, or keeps the data, goes through as before.
	app := db.Service{ProjectID: project.ID, Name: "web", Type: db.ServiceTypeApplication}
	must(t, f.database.Create(&app).Error)
	admin := f.person(t, "admin", db.RoleAdmin)
	for _, c := range []call{
		{"destroying a stack and keeping its volumes", "POST", org + proj + "/stacks/" + stack.ID.String() + "/destroy", map[string]any{"delete_volumes": false, "delete_routes": false}},
		{"keeping a member a member", "PATCH", org + "/members/" + bob.String(), map[string]any{"role": "member"}},
		{"keeping an admin an admin", "PATCH", org + "/members/" + admin.String(), map[string]any{"role": "admin"}},
		{"planning the Dokploy migration", "POST", "/api/v1/system/migrate/dokploy/plan", map[string]any{}},
		{"inviting a member", "POST", org + "/invitations", map[string]any{"email": "m@example.test", "role": "member"}},
		{"deleting an app", "DELETE", org + proj + "/services/" + app.ID.String(), nil},
		{"reading a database", "POST", org + proj + svc + "/db/query", map[string]any{"query": "SELECT 1", "read_only": true}},
		{"keeping a database's backups longer", "PATCH", org + proj + svc + "/backups/" + backup.ID.String(), map[string]any{"retention_days": 60}},
		{"adding a backup that keeps longer", "POST", org + proj + svc + "/backups", map[string]any{"storage_integration_id": storage.ID, "schedule": "0 2 * * *", "retention_days": 90}},
		{"keeping a short backup longer", "PATCH", org + proj + svc + "/backups/" + short.ID.String(), map[string]any{"retention_days": 10, "path_prefix": "short"}},
		{"pausing a backup that never ran, as the Dokploy migration does", "PATCH", org + proj + svc + "/backups/" + short.ID.String(), map[string]any{"enabled": false}},
		{"changing only when a backup runs", "PATCH", org + proj + svc + "/backups/" + backup.ID.String(), map[string]any{"schedule": "0 3 * * *"}},
		{"keeping the system's backups longer", "PUT", org + "/system-backup", systemBackup(90)},
		{"removing an orphan and keeping its data", "DELETE", org + "/cluster/orphans/shop/old", nil},
	} {
		if resp := send(c); problemTitle(t, resp) == ReauthRequiredTitle {
			t.Errorf("%s asked to confirm", c.name)
		}
	}

	// Enforcing the mesh's policy is the server owner's, another organisation's owner included.
	other := db.Organization{Name: "Other", Slug: "other"}
	must(t, f.database.Create(&other).Error)
	stranger := f.person(t, "stranger", db.RoleMember)
	must(t, f.database.Create(&db.OrganizationMember{OrganizationID: other.ID, UserID: stranger, Role: db.RoleOwner}).Error)
	if resp := f.api.PutCtx(f.session(t, stranger, time.Minute), "/api/v1/orgs/"+other.ID.String()+"/mesh/enforced", map[string]any{"enforced": false}).Result(); resp.StatusCode != http.StatusForbidden {
		t.Errorf("another organisation's owner stops enforcing the mesh policy: %d, want 403", resp.StatusCode)
	}
}

// The alert says what went: the volumes only when they were deleted too.
func TestTheAlertOfADestroyedStackSaysWhatWent(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	bot := f.agent(t, "cleaner", db.RoleAdmin)
	must(t, f.database.Model(&db.User{}).Where("id = ?", bot).Update("may_confirm", true).Error)
	project := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop"}
	must(t, f.database.Create(&project).Error)
	told := f.told(t)
	for volumes, want := range map[bool]string{false: "destroyed a stack that holds a database", true: "destroyed a stack and its volumes"} {
		*told = nil
		stack := db.Stack{ProjectID: project.ID, Name: "data", Spec: "services: {}"}
		must(t, f.database.Create(&stack).Error)
		must(t, f.database.Create(&db.Service{ProjectID: project.ID, StackID: &stack.ID, Name: "pg", Type: db.ServiceTypeDatabase}).Error)
		resp := f.api.PostCtx(as(bot, middleware.CredentialAgent), "/api/v1/orgs/"+f.org.ID.String()+"/projects/"+project.ID.String()+"/stacks/"+stack.ID.String()+"/destroy", map[string]any{"delete_volumes": volumes, "delete_routes": false})
		if resp.Code != http.StatusOK || len(*told) != 1 || !strings.Contains((*told)[0], want) {
			t.Errorf("volumes deleted %v: %d, told %v, want %q", volumes, resp.Code, *told, want)
		}
	}
}

// A key for an agent that is not there says so.
func TestAKeyForAnUnknownAgentNamesTheAgent(t *testing.T) {
	f := newReauthFixture(t)
	admin := f.person(t, "admin", db.RoleAdmin)
	resp := f.api.PostCtx(f.session(t, admin, time.Minute), "/api/v1/orgs/"+f.org.ID.String()+"/agents/"+uuid.NewString()+"/tokens", map[string]any{"name": "k"})
	if resp.Code != http.StatusNotFound || !strings.Contains(resp.Body.String(), "that agent is not in this organisation") {
		t.Errorf("%d %s, want a 404 naming the agent", resp.Code, resp.Body)
	}
}

// AGENT_DELETES_PROJECTS lets an agent's key delete a project: where it is
// set only, that key only, and a project only.
func TestAnAgentsKeyDeletesAProjectWhereTheOperatorLetsIt(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	owner := f.person(t, "owner", db.RoleOwner)
	bot := f.agent(t, "operator", db.RoleAdmin)
	viewer := f.agent(t, "viewer", db.RoleMember)
	org := "/api/v1/orgs/" + f.org.ID.String()
	project := db.Project{OrganizationID: f.org.ID, Name: "space", Slug: "space"}
	must(t, f.database.Create(&project).Error)
	database := db.Service{ProjectID: project.ID, Name: "pg", Type: db.ServiceTypeDatabase}
	must(t, f.database.Create(&database).Error)
	path := org + "/projects/" + project.ID.String()
	key := as(bot, middleware.CredentialAgent)

	if code := f.api.DeleteCtx(key, path).Code; code != http.StatusForbidden {
		t.Fatalf("an agent's key without the setting: %d, want 403", code)
	}

	f.h.cfg.AgentDeletesProjects = true
	for name, ctx := range map[string]context.Context{
		"an application connected as the agent": as(bot, middleware.CredentialOAuth),
		"a person on an old sign-in":            f.session(t, owner, 20*time.Minute),
		"an agent with no right to it":          as(viewer, middleware.CredentialAgent),
	} {
		if code := f.api.DeleteCtx(ctx, path).Code; code != http.StatusForbidden && code != http.StatusNotFound {
			t.Errorf("%s, with the setting: %d, want a refusal", name, code)
		}
	}
	if code := f.api.DeleteCtx(key, path+"/services/"+database.ID.String()).Code; code != http.StatusForbidden {
		t.Errorf("deleting only a database with the key: %d, want 403", code)
	}
	if resp := f.api.DeleteCtx(key, path); resp.Code != http.StatusNoContent {
		t.Fatalf("an agent's key with the setting: %d, want 204: %s", resp.Code, resp.Body)
	}
	if n := f.database.First(&db.Project{}, "id = ?", project.ID).RowsAffected; n != 0 {
		t.Error("the project is still there")
	}
}
