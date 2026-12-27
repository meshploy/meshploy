package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
	"github.com/pquerna/otp/totp"
)

// cliToken is a CLI login userID approved ago, and the header it sends.
func (f *reauthFixture) cliToken(t *testing.T, userID uuid.UUID, ago time.Duration) (context.Context, string) {
	ctx := f.cli(t, userID)
	must(t, f.database.Model(&db.CLIToken{}).Where("user_id = ?", userID).Update("created_at", time.Now().Add(-ago)).Error)
	return ctx, "Authorization: Bearer " + middleware.CLITokenFromContext(ctx)
}

func (f *reauthFixture) remove(ctx context.Context, target uuid.UUID, body ...any) *http.Response {
	path := "/api/v1/orgs/" + f.org.ID.String() + "/members/" + target.String()
	return f.api.DeleteCtx(ctx, path, body...).Result()
}

func TestRemovingAMemberAsksAPersonToConfirmItIsThem(t *testing.T) {
	f := newReauthFixture(t)
	admin := f.person(t, "admin", db.RoleAdmin)
	bob, carol := f.person(t, "bob", db.RoleMember), f.person(t, "carol", db.RoleMember)

	resp := f.remove(f.session(t, admin, 20*time.Minute), bob)
	if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
		t.Fatalf("an old, unconfirmed sign-in: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}
	if resp := f.remove(f.session(t, admin, time.Minute), carol); resp.StatusCode != http.StatusOK {
		t.Fatalf("a sign-in made a minute ago: %d, want 200", resp.StatusCode)
	}
}

func TestOnlyAPersonIsAskedToConfirm(t *testing.T) {
	f := newReauthFixture(t)
	admin := f.person(t, "admin", db.RoleAdmin)
	bot := f.agent(t, "offboarding", db.RoleAdmin)
	must(t, f.database.Model(&db.User{}).Where("id = ?", bot).Update("may_confirm", true).Error)
	member := func(name string) uuid.UUID { return f.person(t, name, db.RoleMember) }

	for _, c := range []middleware.Credential{middleware.CredentialAgent, middleware.CredentialOAuth} {
		if resp := f.remove(as(bot, c), member("a-"+string(c))); resp.StatusCode != http.StatusOK {
			t.Errorf("an agent allowed, through %s: %d, want 200", c, resp.StatusCode)
		}
	}
	resp := f.remove(as(admin, middleware.CredentialOAuth), member("c"))
	if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) == ReauthRequiredTitle {
		t.Errorf("an assistant acting as a person: %d, want a 403 it cannot answer by confirming", resp.StatusCode)
	}

	ctx, header := f.cliToken(t, admin, 20*time.Minute)
	if resp := f.remove(ctx, member("d"), header); resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
		t.Errorf("an old, unconfirmed CLI login: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}
	// A CLI login is approved from a console session, which may be one in the
	// wrong hands long after its person signed in: a new one confirms too.
	other := f.person(t, "other-admin", db.RoleAdmin)
	ctx, header = f.cliToken(t, other, time.Minute)
	if resp := f.remove(ctx, member("e"), header); resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
		t.Errorf("a CLI login made a minute ago, never confirmed: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}
}

// told is what a channel that follows agents' confirmed actions has received.
func (f *reauthFixture) told(t *testing.T) *[]string {
	var told []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		told = append(told, string(body))
	}))
	t.Cleanup(hook.Close)
	_, err := f.svc.Notifications.Create(context.Background(), f.org.ID, service.CreateNotificationInput{
		Name: "ops", Type: db.NotificationWebhook, Config: map[string]string{"url": hook.URL},
		Events: []string{"agent.confirmed_action"},
	})
	must(t, err)
	return &told
}

// What an agent did is told even when its request was cut, or failed once
// something may be gone; a refusal is not.
func TestAnAgentCutShortIsStillTold(t *testing.T) {
	f := newReauthFixture(t)
	bot := f.agent(t, "cleaner", db.RoleAdmin)
	must(t, f.database.Model(&db.User{}).Where("id = ?", bot).Update("may_confirm", true).Error)
	told := f.told(t)
	var end func() error
	huma.Delete(f.api, "/data", func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		if err := f.h.requireReauth(ctx, "deleted a database"); err != nil {
			return nil, err
		}
		return nil, end()
	})
	for _, c := range []struct {
		name string
		end  func(hangUp func()) error
		want string
	}{
		{"done", func(func()) error { return nil }, "deleted a database"},
		{"hung up", func(hangUp func()) error { hangUp(); return nil }, "may not have finished"},
		{"hung up, then refused", func(hangUp func()) error { hangUp(); return huma.Error400BadRequest("context canceled") }, "may not have finished"},
		{"failed half way", func(func()) error { return errors.New("the second one failed") }, "may not have finished"},
		{"refused", func(func()) error { return huma.Error422UnprocessableEntity("no") }, ""},
	} {
		*told = nil
		ctx, hangUp := context.WithCancel(as(bot, middleware.CredentialAgent))
		end = func() error { return c.end(hangUp) }
		f.api.DeleteCtx(ctx, "/data")
		hangUp()
		if c.want == "" && len(*told) == 0 {
			continue
		}
		if len(*told) != 1 || c.want == "" || !strings.Contains((*told)[0], c.want) || (c.name == "done") == strings.Contains((*told)[0], "may not") {
			t.Errorf("%s: told %v, want %q", c.name, *told, c.want)
		}
	}
}

func TestAnAgentDoesWhatAsksToConfirmOnlyOnceAllowed(t *testing.T) {
	f := newReauthFixture(t)
	admin := f.person(t, "admin", db.RoleAdmin)
	bot := f.agent(t, "offboarding", db.RoleAdmin)
	member := func(name string) uuid.UUID { return f.person(t, name, db.RoleMember) }
	told := f.told(t)

	resp := f.remove(as(bot, middleware.CredentialAgent), member("a"))
	if resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) == ReauthRequiredTitle {
		t.Fatalf("an agent not allowed: %d, want a 403 that confirming cannot answer", resp.StatusCode)
	}

	path := "/api/v1/orgs/" + f.org.ID.String() + "/agents/" + bot.String()
	allow := map[string]any{"may_confirm": true}
	if resp := f.api.PatchCtx(f.session(t, admin, 20*time.Minute), path, allow).Result(); resp.StatusCode != http.StatusForbidden || problemTitle(t, resp) != ReauthRequiredTitle {
		t.Fatalf("allowing it from an old sign-in: %d, want 403 %q", resp.StatusCode, ReauthRequiredTitle)
	}
	if code := f.api.PatchCtx(f.session(t, admin, time.Minute), path, allow).Code; code != http.StatusNoContent {
		t.Fatalf("allowing it from a fresh sign-in: %d, want 204", code)
	}
	var listed []AgentDTO
	_ = json.NewDecoder(f.api.GetCtx(f.session(t, admin, time.Minute), "/api/v1/orgs/"+f.org.ID.String()+"/agents").Result().Body).Decode(&listed)
	if len(listed) != 1 || !listed[0].MayConfirm {
		t.Errorf("the agent's page does not show it allowed: %+v", listed)
	}

	// A removal that fails tells no one: the channels hear of what was done.
	notTheirs := map[string]any{"remove_nodes": []string{uuid.NewString()}}
	if resp := f.remove(as(bot, middleware.CredentialAgent), member("c"), notTheirs); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("an agent naming a machine not theirs: %d, want 422", resp.StatusCode)
	}
	if len(*told) != 0 {
		t.Errorf("a failed removal was told: %v", *told)
	}
	if resp := f.remove(as(bot, middleware.CredentialAgent), member("b")); resp.StatusCode != http.StatusOK {
		t.Fatalf("an agent allowed: %d, want 200", resp.StatusCode)
	}
	if len(*told) != 1 || !strings.Contains((*told)[0], "offboarding") {
		t.Errorf("the workspace was not told which agent did it: %v", *told)
	}
}

func TestConfirmingItIsYouLetsTheRemovalThrough(t *testing.T) {
	f := newReauthFixture(t)
	admin := f.person(t, "admin", db.RoleAdmin) // two-factor on
	plain := f.person(t, "plain", db.RoleAdmin)
	must(t, f.database.Model(&db.User{}).Where("id = ?", plain).Updates(map[string]any{"totp_enabled": false, "totp_secret": ""}).Error)
	member := func(name string) uuid.UUID { return f.person(t, name, db.RoleMember) }
	reauth := func(ctx context.Context, body map[string]any, header ...any) int {
		return f.api.PostCtx(ctx, "/api/v1/me/reauth", append(header, body)...).Code
	}
	code := func() string {
		c, err := totp.GenerateCode(totpSecret, time.Now())
		must(t, err)
		return c
	}

	// Without two-factor, the password.
	session := f.session(t, plain, time.Hour)
	if got := reauth(session, map[string]any{"password": "wrong"}); got != http.StatusUnprocessableEntity {
		t.Fatalf("a wrong password: %d, want 422", got)
	}
	if resp := f.remove(session, member("a")); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("after a wrong password: %d, want 403", resp.StatusCode)
	}
	if got := reauth(session, map[string]any{"password": "password123"}); got != http.StatusNoContent {
		t.Fatalf("the right password: %d, want 204", got)
	}
	if resp := f.remove(session, member("b")); resp.StatusCode != http.StatusOK {
		t.Fatalf("after the password: %d, want 200", resp.StatusCode)
	}

	// With two-factor, the code, and the password is not enough.
	ctx, header := f.cliToken(t, admin, time.Hour)
	if got := reauth(ctx, map[string]any{"password": "password123"}, header); got != http.StatusUnprocessableEntity {
		t.Fatalf("a password from someone with two-factor: %d, want 422", got)
	}
	if got := reauth(ctx, map[string]any{"code": code()}, header); got != http.StatusNoContent {
		t.Fatalf("an authenticator code from the CLI: %d, want 204", got)
	}
	if resp := f.remove(ctx, member("c"), header); resp.StatusCode != http.StatusOK {
		t.Fatalf("the CLI after its code: %d, want 200", resp.StatusCode)
	}
}

// connect is an assistant userID connects in the organisation, as an agent
// when agentID is set.
func (f *reauthFixture) connect(t *testing.T, name string, userID uuid.UUID, agentID *uuid.UUID) {
	ctx := context.Background()
	client, _, err := f.svc.OAuth.Register(ctx, service.OAuthClientInput{ClientName: name, RedirectURIs: []string{"http://127.0.0.1:9/cb"}, AuthMethod: "none"})
	must(t, err)
	_, err = f.svc.OAuth.Approve(ctx, service.OAuthAuthorize{ClientID: client.ClientID, RedirectURI: "http://127.0.0.1:9/cb",
		CodeChallenge: "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", ChallengeMethod: "S256"}, f.org.ID, userID, agentID)
	must(t, err)
}

func TestRemovingSomeoneDisconnectsTheirAssistants(t *testing.T) {
	f := newReauthFixture(t)
	owner, leaving, staying := f.person(t, "owner", db.RoleOwner), f.person(t, "leaving", db.RoleAdmin), f.person(t, "staying", db.RoleAdmin)
	bot := f.agent(t, "deploy-bot", db.RoleMember)
	f.connect(t, "as-them", leaving, nil)
	f.connect(t, "as-the-bot", leaving, &bot)
	f.connect(t, "someone-else", staying, &bot)

	if resp := f.remove(f.session(t, owner, time.Minute), leaving); resp.StatusCode != http.StatusOK {
		t.Fatalf("remove: %d", resp.StatusCode)
	}
	conns, err := f.svc.OAuth.Connections(context.Background(), f.org.ID, nil, nil)
	must(t, err)
	for _, c := range conns {
		if revoked := c.RevokedAt != nil; revoked != (c.ClientName != "someone-else") {
			t.Errorf("%s: revoked %v", c.ClientName, revoked)
		}
	}
	if len(conns) != 3 {
		t.Fatalf("%d connections listed, want 3", len(conns))
	}
}

func (f *reauthFixture) machine(t *testing.T, name string, owner uuid.UUID, role db.MeshRole) uuid.UUID {
	n := db.Node{OrganizationID: f.org.ID, Name: name, OwnerID: &owner, MeshRole: role}
	must(t, f.database.Create(&n).Error)
	return n.ID
}

func (f *reauthFixture) agentToken(t *testing.T, agentID, by uuid.UUID, name string) (uuid.UUID, string) {
	raw, tok, err := f.svc.Agents.AddToken(context.Background(), f.org.ID, agentID, name, nil, by)
	must(t, err)
	return tok.ID, raw
}

func TestRemovingSomeoneTakesWhatWasChosenWithThem(t *testing.T) {
	f := newReauthFixture(t)
	owner, leaving := f.person(t, "owner", db.RoleOwner), f.person(t, "leaving", db.RoleAdmin)
	bot := f.agent(t, "deploy-bot", db.RoleMember)
	laptop, desk := f.machine(t, "laptop", leaving, db.MeshRoleMesh), f.machine(t, "desk", leaving, db.MeshRoleMesh)
	worker := f.machine(t, "worker", leaving, db.MeshRoleWorkload)
	prod, prodRaw := f.agentToken(t, bot, leaving, "lovable-prod")
	_, ciRaw := f.agentToken(t, bot, leaving, "ci")

	// Named twice, as a hand-written call may: still theirs.
	body := map[string]any{"remove_nodes": []uuid.UUID{laptop, laptop}, "revoke_agent_tokens": []uuid.UUID{prod, prod}}
	resp := f.remove(f.session(t, owner, time.Minute), leaving, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove: %d", resp.StatusCode)
	}
	// It answers what it took, so a client can tell it from a server that
	// takes nothing but the person.
	var took struct {
		Nodes  []uuid.UUID `json:"removed_nodes"`
		Tokens []uuid.UUID `json:"revoked_agent_tokens"`
	}
	must(t, json.NewDecoder(resp.Body).Decode(&took))
	if len(took.Nodes) != 1 || took.Nodes[0] != laptop || len(took.Tokens) != 1 || took.Tokens[0] != prod {
		t.Errorf("answered %+v, want the laptop and lovable-prod, once each", took)
	}
	ctx := context.Background()
	for id, leaves := range map[uuid.UUID]bool{laptop: true, desk: false, worker: false} {
		n, err := f.svc.Nodes.Get(ctx, id)
		must(t, err)
		if (n.RemovalRequestedAt != nil) != leaves {
			t.Errorf("%s leaving the mesh: %v, want %v", n.Name, n.RemovalRequestedAt != nil, leaves)
		}
		// What stays is the workspace's own from now on.
		if !leaves && n.OwnerID != nil {
			t.Errorf("%s still acts as someone who left", n.Name)
		}
	}
	if _, ok := f.svc.Agents.ResolveToken(ctx, prodRaw); ok {
		t.Error("the chosen agent token still works")
	}
	if _, ok := f.svc.Agents.ResolveToken(ctx, ciRaw); !ok {
		t.Error("the agent token left alone stopped working")
	}
}

func TestOnlyWhatIsTheirsGoesWithThem(t *testing.T) {
	f := newReauthFixture(t)
	owner, leaving, staying := f.person(t, "owner", db.RoleOwner), f.person(t, "leaving", db.RoleMember), f.person(t, "staying", db.RoleMember)
	bot := f.agent(t, "deploy-bot", db.RoleMember)
	theirs := f.machine(t, "laptop", leaving, db.MeshRoleMesh)
	worker := f.machine(t, "worker", leaving, db.MeshRoleWorkload)
	othersMachine := f.machine(t, "desk", staying, db.MeshRoleMesh)
	othersToken, _ := f.agentToken(t, bot, staying, "theirs")

	for what, body := range map[string]map[string]any{
		"someone else's machine":    {"remove_nodes": []uuid.UUID{theirs, othersMachine}},
		"a machine of the cluster":  {"remove_nodes": []uuid.UUID{worker}},
		"a token someone else made": {"revoke_agent_tokens": []uuid.UUID{othersToken}},
	} {
		if resp := f.remove(f.session(t, owner, time.Minute), leaving, body); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d, want 422", what, resp.StatusCode)
		}
	}
	if _, err := f.svc.Orgs.MemberRole(context.Background(), f.org.ID, leaving); err != nil {
		t.Error("a refused removal still removed them")
	}
	if n, _ := f.svc.Nodes.Get(context.Background(), theirs); n.RemovalRequestedAt != nil {
		t.Error("a refused removal still took their machine")
	}
}

func TestSomeoneLeftWithNoWorkspaceIsSignedOut(t *testing.T) {
	f := newReauthFixture(t)
	owner := f.person(t, "owner", db.RoleOwner)
	gone, elsewhere := f.person(t, "gone", db.RoleMember), f.person(t, "elsewhere", db.RoleMember)
	other := db.Organization{Name: "Other", Slug: "other"}
	must(t, f.database.Create(&other).Error)
	must(t, f.database.Create(&db.OrganizationMember{OrganizationID: other.ID, UserID: elsewhere, Role: db.RoleMember}).Error)

	signedIn := map[uuid.UUID]func() (console, cli bool){}
	for _, who := range []uuid.UUID{gone, elsewhere} {
		sid := middleware.SessionFromContext(f.session(t, who, time.Minute))
		_, header := f.cliToken(t, who, time.Minute)
		raw := header[len("Authorization: Bearer "):]
		signedIn[who] = func() (console, cli bool) {
			_, cli = f.svc.CLILogins.ResolveToken(context.Background(), raw)
			return f.svc.Sessions.Resolve(context.Background(), sid, who), cli
		}
		if resp := f.remove(f.session(t, owner, time.Minute), who); resp.StatusCode != http.StatusOK {
			t.Fatalf("remove: %d", resp.StatusCode)
		}
	}
	if console, cli := signedIn[gone](); console || cli {
		t.Errorf("someone left with no workspace is still signed in: console %v, CLI %v", console, cli)
	}
	if console, cli := signedIn[elsewhere](); !console || !cli {
		t.Errorf("someone still in another workspace was signed out: console %v, CLI %v", console, cli)
	}
}

// The agent tokens someone made are found by who made them: what the console,
// the CLI and the MCP offer to revoke when that person leaves.
func TestAnAgentTokenSaysWhoMadeIt(t *testing.T) {
	f := newReauthFixture(t)
	admin := f.person(t, "admin", db.RoleAdmin)
	bot := f.agent(t, "deploy-bot", db.RoleMember)
	f.agentToken(t, bot, admin, "ci")
	var listed []struct {
		Tokens []struct {
			CreatedBy string `json:"created_by"`
		} `json:"tokens"`
	}
	must(t, json.NewDecoder(f.api.GetCtx(f.session(t, admin, time.Minute), "/api/v1/orgs/"+f.org.ID.String()+"/agents").Result().Body).Decode(&listed))
	if len(listed) != 1 || len(listed[0].Tokens) != 1 || listed[0].Tokens[0].CreatedBy != admin.String() {
		t.Fatalf("listed %+v, want the token made by %s", listed, admin)
	}
}

// A plain member leaves by themselves, with their machine; nobody else goes.
func TestAMemberLeavesWithTheirMachine(t *testing.T) {
	f := newReauthFixture(t)
	bob := f.person(t, "bob", db.RoleMember)
	laptop := f.machine(t, "laptop", bob, db.MeshRoleMesh)
	if resp := f.remove(f.session(t, bob, time.Minute), bob, map[string]any{"remove_nodes": []uuid.UUID{laptop}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("leave: %d, want 200", resp.StatusCode)
	}
	if _, err := f.svc.Orgs.MemberRole(context.Background(), f.org.ID, bob); err == nil {
		t.Error("still a member after leaving")
	}
	if n, err := f.svc.Nodes.Get(context.Background(), laptop); err != nil || n.RemovalRequestedAt == nil {
		t.Errorf("their laptop stays on the mesh (%v)", err)
	}
}

func TestRemovingAnAgentAsAMemberIsRefused(t *testing.T) {
	f := newReauthFixture(t)
	owner := f.person(t, "owner", db.RoleOwner)
	if resp := f.remove(f.session(t, owner, time.Minute), f.agent(t, "deploy-bot", db.RoleMember)); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("remove an agent: %d, want 422", resp.StatusCode)
	}
}
