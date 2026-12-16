package service_test

import (
	"context"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

// Adding someone who is here already is refused: a second membership would
// give them a second role, and the owner could be taken for a plain member.
func TestAddMemberRefusesSomeoneAlreadyHere(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	owner, err := svcs.Auth.Register(ctx, service.RegisterInput{Username: "owner", Email: "owner@example.com", Password: "password123"})
	require.NoError(t, err)
	org, err := svcs.Orgs.First(ctx)
	require.NoError(t, err)

	_, err = svcs.Orgs.AddMember(ctx, org.ID, service.AddMemberInput{Email: owner.Email, Role: meshdb.RoleMember})
	require.ErrorIs(t, err, service.ErrAlreadyMember)
	members, err := svcs.Orgs.ListMembers(ctx, org.ID)
	require.NoError(t, err)
	require.Len(t, members, 1)
	require.Equal(t, meshdb.RoleOwner, members[0].Role)
}

// An account with no password that belongs to an organization is someone's, who
// signs in some other way. Whoever holds an invitation to its address, which
// the admin who made it does, must not set its password and sign in as them.
func TestAnInvitationDoesNotTakeOverAMembersAccount(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	home := meshdb.Organization{Name: "Home", Slug: "home"}
	other := meshdb.Organization{Name: "Other", Slug: "other"}
	require.NoError(t, gdb.Create(&home).Error)
	require.NoError(t, gdb.Create(&other).Error)
	owner := meshdb.User{Username: "owner", Email: "owner@example.com"}
	require.NoError(t, gdb.Create(&owner).Error)
	require.NoError(t, gdb.Create(&meshdb.OrganizationMember{OrganizationID: home.ID, UserID: owner.ID, Role: meshdb.RoleOwner}).Error)

	// Invited to their own organization, or from another.
	for _, org := range []meshdb.Organization{home, other} {
		inv, err := svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "Owner@example.com", meshdb.RoleMember)
		require.NoError(t, err)
		_, err = svcs.Orgs.AcceptInvitation(ctx, inv.Token, "intruder", "intruder-password")
		require.ErrorIs(t, err, service.ErrInvitationAccountExists, org.Name)
		require.True(t, svcs.Orgs.InvitationAccountExists(ctx, inv.Email), "they are asked to sign in and join")
	}
	var got meshdb.User
	require.NoError(t, gdb.First(&got, "id = ?", owner.ID).Error)
	require.Empty(t, got.Password)
	require.Equal(t, "owner", got.Username)
	role, err := svcs.Orgs.MemberRole(ctx, home.ID, owner.ID)
	require.NoError(t, err)
	require.Equal(t, meshdb.RoleOwner, role)
}
