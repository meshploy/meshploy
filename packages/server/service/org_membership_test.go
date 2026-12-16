package service_test

import (
	"context"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

	assert.ErrorIs(t, svcs.Orgs.RemoveMember(ctx, org, owner.ID), service.ErrOwnerMembership)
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
