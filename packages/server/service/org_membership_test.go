package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const dropMembershipIndex = "DROP INDEX idx_one_membership_per_person"

// The owner stays the owner whatever else they hold in the organization: a
// second membership beside the owner's neither lets them be removed nor
// demoted.
func TestTheOwnerCannotBeRemovedOrDemoted(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	svcs := newServices(db)
	owner, err := svcs.Auth.Register(ctx, service.RegisterInput{Username: "alice", Email: "alice@example.com", Password: "password123"})
	require.NoError(t, err)
	orgs, err := svcs.Orgs.ListForUser(ctx, owner.ID)
	require.NoError(t, err)
	org := orgs[0].ID

	require.NoError(t, db.Exec(dropMembershipIndex).Error)
	for range 8 {
		require.NoError(t, db.Create(&meshdb.OrganizationMember{OrganizationID: org, UserID: owner.ID, Role: meshdb.RoleMember}).Error)
	}

	assert.ErrorIs(t, svcs.Orgs.RemoveMember(ctx, org, owner.ID, service.MemberLeaving{}), service.ErrOwnerMembership)
	assert.ErrorIs(t, svcs.Orgs.UpdateMemberRole(ctx, org, owner.ID, meshdb.RoleMember), service.ErrOwnerMembership)

	var owners int64
	require.NoError(t, db.Model(&meshdb.OrganizationMember{}).Where("user_id = ? AND role = ?", owner.ID, meshdb.RoleOwner).Count(&owners).Error)
	assert.EqualValues(t, 1, owners)
}

// Migrating a database holding several memberships of one person leaves one,
// the highest role's, touches nobody else's, and refuses another from then on.
func TestMigrateLeavesOneMembershipPerPerson(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	svcs := newServices(db)
	owner, err := svcs.Auth.Register(ctx, service.RegisterInput{Username: "alice", Email: "alice@example.com", Password: "password123"})
	require.NoError(t, err)
	orgs, err := svcs.Orgs.ListForUser(ctx, owner.ID)
	require.NoError(t, err)
	org := orgs[0].ID
	bob := meshdb.User{Username: "bob", Email: "bob@example.com", Kind: meshdb.UserHuman}
	carol := meshdb.User{Username: "carol", Email: "carol@example.com", Kind: meshdb.UserHuman}
	require.NoError(t, db.Create(&bob).Error)
	require.NoError(t, db.Create(&carol).Error)

	require.NoError(t, db.Exec(dropMembershipIndex).Error)
	add := func(u meshdb.User, r meshdb.MemberRole) error {
		return db.Create(&meshdb.OrganizationMember{OrganizationID: org, UserID: u.ID, Role: r}).Error
	}
	require.NoError(t, add(*owner, meshdb.RoleMember))
	require.NoError(t, add(*owner, meshdb.RoleAdmin))
	require.NoError(t, add(bob, meshdb.RoleMember))
	require.NoError(t, add(bob, meshdb.RoleAdmin))
	require.NoError(t, add(carol, meshdb.RoleMember))

	require.NoError(t, meshdb.Migrate(db))
	require.NoError(t, meshdb.Migrate(db), "and again, on the next start")

	members, err := svcs.Orgs.ListMembers(ctx, org)
	require.NoError(t, err)
	got := map[string]meshdb.MemberRole{}
	for _, m := range members {
		got[m.User.Username] = m.Role
	}
	assert.Len(t, members, 3)
	assert.Equal(t, map[string]meshdb.MemberRole{"alice": meshdb.RoleOwner, "bob": meshdb.RoleAdmin, "carol": meshdb.RoleMember}, got)

	assert.Error(t, add(carol, meshdb.RoleAdmin), "a second membership is refused")
}

// memberOf adds a person to each of orgs.
func memberOf(t *testing.T, gdb *gorm.DB, role meshdb.MemberRole, orgs ...uuid.UUID) meshdb.User {
	t.Helper()
	u := meshdb.User{Username: "leaving", Email: "leaving@example.com", Kind: meshdb.UserHuman}
	require.NoError(t, gdb.Create(&u).Error)
	for _, org := range orgs {
		require.NoError(t, gdb.Create(&meshdb.OrganizationMember{OrganizationID: org, UserID: u.ID, Role: role}).Error)
	}
	return u
}

// What goes with someone removed is theirs alone, however it is named, and
// what stays of theirs becomes the organisation's.
func TestRemovingSomeoneTakesOnlyWhatIsTheirs(t *testing.T) {
	ctx := context.Background()
	svcs, org, owner, gdb := setupAgentFixture(t)
	leaving := memberOf(t, gdb, meshdb.RoleMember, org)
	machine := func(name string, by uuid.UUID) uuid.UUID {
		n := meshdb.Node{OrganizationID: org, Name: name, OwnerID: &by, MeshRole: meshdb.MeshRoleMesh}
		require.NoError(t, gdb.Create(&n).Error)
		return n.ID
	}
	laptop, desk, owners := machine("laptop", leaving.ID), machine("desk", leaving.ID), machine("owners", owner)

	err := svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{Nodes: []uuid.UUID{laptop, owners}})
	require.ErrorIs(t, err, service.ErrNotTheirs)

	require.NoError(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{Nodes: []uuid.UUID{laptop, laptop}}), "named twice, still theirs")
	var gone, kept meshdb.Node
	require.NoError(t, gdb.First(&gone, "id = ?", laptop).Error)
	require.NotNil(t, gone.RemovalRequestedAt, "the laptop chosen leaves the mesh")
	require.Nil(t, gone.OwnerID, "nor is it theirs again if its removal is cancelled")
	require.NoError(t, gdb.First(&kept, "id = ?", desk).Error)
	require.Nil(t, kept.RemovalRequestedAt, "the desk stays")
	require.Nil(t, kept.OwnerID, "the desk is the organisation's")
}

// A machine of theirs already leaving the mesh is still theirs to name: the
// removal goes through and its first request to leave stands.
func TestAMachineAlreadyLeavingGoesWithThem(t *testing.T) {
	ctx := context.Background()
	svcs, org, _, gdb := setupAgentFixture(t)
	leaving := memberOf(t, gdb, meshdb.RoleMember, org)
	asked := time.Now().Add(-time.Hour).Truncate(time.Second)
	laptop := meshdb.Node{OrganizationID: org, Name: "laptop", OwnerID: &leaving.ID, MeshRole: meshdb.MeshRoleMesh, RemovalRequestedAt: &asked}
	require.NoError(t, gdb.Create(&laptop).Error)

	require.NoError(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{Nodes: []uuid.UUID{laptop.ID}}))
	var got meshdb.Node
	require.NoError(t, gdb.First(&got, "id = ?", laptop.ID).Error)
	require.WithinDuration(t, asked, *got.RemovalRequestedAt, time.Second, "its first request to leave stands")
}

// What goes with someone is held to the organisation named: their machine or
// their agent's token in another organisation is not reached through this one.
func TestAnotherOrganisationsThingsAreNotReached(t *testing.T) {
	ctx := context.Background()
	svcs, org, _, gdb := setupAgentFixture(t)
	other := meshdb.Organization{Name: "Other", Slug: "other"}
	require.NoError(t, gdb.Create(&other).Error)
	leaving := memberOf(t, gdb, meshdb.RoleAdmin, org, other.ID)
	elsewhere := meshdb.Node{OrganizationID: other.ID, Name: "laptop", OwnerID: &leaving.ID, MeshRole: meshdb.MeshRoleMesh}
	require.NoError(t, gdb.Create(&elsewhere).Error)
	theirBot, _, err := svcs.Agents.CreateAgent(ctx, other.ID, "bot", meshdb.RoleMember, "ci", nil, leaving.ID)
	require.NoError(t, err)
	var token meshdb.AgentToken
	require.NoError(t, gdb.First(&token, "agent_id = ?", theirBot.ID).Error)

	require.ErrorIs(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{Nodes: []uuid.UUID{elsewhere.ID}}), service.ErrNotTheirs, "a machine of theirs in another organisation")
	require.ErrorIs(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{AgentTokens: []uuid.UUID{token.ID}}), service.ErrNotTheirs, "a token they made in another organisation")
	require.Error(t, svcs.Agents.SetMayConfirm(ctx, org, theirBot.ID, true), "an agent of another organisation")
	require.False(t, svcs.Agents.MayConfirm(ctx, theirBot.ID))
}

// What is theirs in another organisation stays theirs, unnamed as well.
func TestLeavingOneOrganisationTouchesNothingInAnother(t *testing.T) {
	ctx := context.Background()
	svcs, org, _, gdb := setupAgentFixture(t)
	other := meshdb.Organization{Name: "Other", Slug: "other"}
	require.NoError(t, gdb.Create(&other).Error)
	leaving := memberOf(t, gdb, meshdb.RoleMember, org, other.ID)
	laptop := meshdb.Node{OrganizationID: other.ID, Name: "laptop", OwnerID: &leaving.ID, MeshRole: meshdb.MeshRoleMesh}
	phone := meshdb.Node{OrganizationID: other.ID, Name: "phone", OwnerID: &leaving.ID, MeshRole: meshdb.MeshRoleMesh, OS: meshdb.NodeOSPhone}
	require.NoError(t, gdb.Create(&laptop).Error)
	require.NoError(t, gdb.Create(&phone).Error)
	assistant := meshdb.OAuthClient{ClientID: "client", ClientName: "assistant"}
	require.NoError(t, gdb.Create(&assistant).Error)
	grant := meshdb.OAuthGrant{ClientRef: assistant.ID, ClientName: "assistant", OrganizationID: other.ID, PrincipalID: leaving.ID, ApprovedBy: leaving.ID}
	require.NoError(t, gdb.Create(&grant).Error)

	require.NoError(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{}))
	for _, id := range []uuid.UUID{laptop.ID, phone.ID} {
		var n meshdb.Node
		require.NoError(t, gdb.First(&n, "id = ?", id).Error)
		require.Equal(t, &leaving.ID, n.OwnerID, "%s is still theirs", n.Name)
		require.Nil(t, n.RemovalRequestedAt, "%s stays on the mesh", n.Name)
	}
	require.NoError(t, gdb.First(&grant, "id = ?", grant.ID).Error)
	require.Nil(t, grant.RevokedAt, "their assistant there stays connected")
}

// Removed as a member, an agent would keep its account and name with no page
// left to delete it from.
func TestAnAgentIsNotRemovedAsAMember(t *testing.T) {
	ctx := context.Background()
	svcs, org, owner, _ := setupAgentFixture(t)
	bot, _, err := svcs.Agents.CreateAgent(ctx, org, "deploy-bot", meshdb.RoleMember, "ci", nil, owner)
	require.NoError(t, err)
	require.ErrorIs(t, svcs.Orgs.RemoveMember(ctx, org, bot.ID, service.MemberLeaving{}), service.ErrAgentMembership)
	require.NoError(t, svcs.Agents.DeleteAgent(ctx, org, bot.ID), "it is still there to delete")
}

func TestATokenRevokedMeanwhileDoesNotStopTheRemoval(t *testing.T) {
	ctx := context.Background()
	svcs, org, owner, gdb := setupAgentFixture(t)
	leaving := memberOf(t, gdb, meshdb.RoleAdmin, org)
	bot, _, err := svcs.Agents.CreateAgent(ctx, org, "bot", meshdb.RoleMember, "ci", nil, owner)
	require.NoError(t, err)
	_, tok, err := svcs.Agents.AddToken(ctx, org, bot.ID, "theirs", nil, leaving.ID)
	require.NoError(t, err)
	require.NoError(t, svcs.Agents.RevokeToken(ctx, org, bot.ID, tok.ID))
	revoked := time.Now().Add(-time.Hour)
	require.NoError(t, gdb.Model(&meshdb.AgentToken{}).Where("id = ?", tok.ID).Update("revoked_at", revoked).Error)
	require.NoError(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{AgentTokens: []uuid.UUID{tok.ID}}))
	var got meshdb.AgentToken
	require.NoError(t, gdb.First(&got, "id = ?", tok.ID).Error)
	require.WithinDuration(t, revoked, *got.RevokedAt, time.Second, "it keeps when it was revoked")
}

// A request made while someone is being removed still finds their session
// live. That check is not reused once they are out.
func TestASessionCheckedDuringTheRemovalEndsWithIt(t *testing.T) {
	ctx := context.Background()
	svcs, org, _, gdb := setupAgentFixture(t)
	leaving := memberOf(t, gdb, meshdb.RoleMember, org)
	sid, err := svcs.Sessions.Start(ctx, leaving.ID, service.Client{})
	require.NoError(t, err)
	during := false
	// CLI tokens are ended right after the sessions, before the commit.
	require.NoError(t, gdb.Callback().Update().Before("gorm:update").Register("test:during", func(tx *gorm.DB) {
		if tx.Statement.Table == "cli_tokens" {
			during = svcs.Sessions.Resolve(ctx, sid, leaving.ID)
		}
	}))
	require.NoError(t, svcs.Orgs.RemoveMember(ctx, org, leaving.ID, service.MemberLeaving{}))
	require.True(t, during, "the request made meanwhile went through")
	require.False(t, svcs.Sessions.Resolve(ctx, sid, leaving.ID), "and the next one does not")
}

// A CLI login they approved, that its machine has not collected yet, is one of
// their sign-ins: it ends with the others, and stays with someone who has
// another organisation.
func TestACLILoginNotCollectedYetEndsWithTheRemoval(t *testing.T) {
	ctx := context.Background()
	svcs, org, _, gdb := setupAgentFixture(t)
	other := meshdb.Organization{Name: "Other", Slug: "other"}
	require.NoError(t, gdb.Create(&other).Error)
	approved := func(who uuid.UUID) string {
		start, err := svcs.CLILogins.Start(ctx, "laptop", "")
		require.NoError(t, err)
		require.NoError(t, svcs.CLILogins.Decide(ctx, start.UserCode, who, true))
		return start.DeviceCode
	}
	gone := memberOf(t, gdb, meshdb.RoleMember, org)
	elsewhere := meshdb.User{Username: "elsewhere", Email: "elsewhere@example.test"}
	require.NoError(t, gdb.Create(&elsewhere).Error)
	for _, id := range []uuid.UUID{org, other.ID} {
		require.NoError(t, gdb.Create(&meshdb.OrganizationMember{OrganizationID: id, UserID: elsewhere.ID, Role: meshdb.RoleMember}).Error)
	}
	goneCode, elsewhereCode := approved(gone.ID), approved(elsewhere.ID)
	for _, who := range []uuid.UUID{gone.ID, elsewhere.ID} {
		require.NoError(t, svcs.Orgs.RemoveMember(ctx, org, who, service.MemberLeaving{}))
	}

	_, err := svcs.CLILogins.Poll(ctx, goneCode)
	require.ErrorIs(t, err, service.ErrCLILoginNotFound, "it hands out no token once they are out")
	poll, err := svcs.CLILogins.Poll(ctx, elsewhereCode)
	require.NoError(t, err)
	require.NotEmpty(t, poll.Token, "someone still in another organisation collects theirs")
}
