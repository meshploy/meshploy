package service_test

import (
	"context"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMachineLimitCountsMachinesThatRunApps(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	orgID := seedOrg(t, gdb, "acme", nil)
	svcs.SetLimits(service.Limits{Machines: 2})

	join := func(name, ip string, role meshdb.MeshRole, os meshdb.NodeOS) (string, error) {
		tok, _, err := svcs.Nodes.CreateProvisioningToken(ctx, orgID, name, nil)
		require.NoError(t, err)
		_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, tok, name, ip, role, os)
		return tok, err
	}

	_, err := join("one", "100.64.0.31", "", meshdb.NodeOSLinux)
	require.NoError(t, err)
	_, err = join("two", "100.64.0.32", "", meshdb.NodeOSLinux)
	require.NoError(t, err)

	// A laptop that only reaches the apps is not a machine the plan counts.
	_, err = join("laptop", "100.64.0.33", "", meshdb.NodeOSDarwin)
	require.NoError(t, err)

	tok, err := join("three", "100.64.0.34", "", meshdb.NodeOSLinux)
	require.ErrorIs(t, err, service.ErrLimitReached)
	assert.Contains(t, err.Error(), "allows 2 machines")

	// The refusal costs no token: with room made, the same one works.
	svcs.SetLimits(service.Limits{Machines: 3})
	_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, tok, "three", "100.64.0.34", "", meshdb.NodeOSLinux)
	require.NoError(t, err)

	t.Run("no limit set allows any number", func(t *testing.T) {
		svcs.SetLimits(service.Limits{})
		_, err := join("four", "100.64.0.35", "", meshdb.NodeOSLinux)
		require.NoError(t, err)
	})
}

func TestPeopleLimitCountsPeopleAndWaitingInvitations(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)

	owner, err := svcs.Auth.Register(ctx, service.RegisterInput{Username: "alice", Email: "alice@example.com", Password: "password123"})
	require.NoError(t, err)
	orgs, err := svcs.Orgs.ListForUser(ctx, owner.ID)
	require.NoError(t, err)
	org := orgs[0]
	svcs.SetLimits(service.Limits{People: 3})

	// The owner and two invitations fill three places.
	bob, err := svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "bob@example.com", meshdb.RoleMember)
	require.NoError(t, err)
	_, err = svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "carol@example.com", meshdb.RoleMember)
	require.NoError(t, err)

	_, err = svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "dave@example.com", meshdb.RoleMember)
	require.ErrorIs(t, err, service.ErrLimitReached)

	// An invited person takes the place their invitation kept.
	_, err = svcs.Orgs.AcceptInvitation(ctx, bob.Token, "bob", "password123")
	require.NoError(t, err)

	_, err = svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "dave@example.com", meshdb.RoleMember)
	require.ErrorIs(t, err, service.ErrLimitReached, "accepting moves a place from waiting to member, it frees none")

	t.Run("an agent takes no place", func(t *testing.T) {
		svcs.SetLimits(service.Limits{People: 4})
		_, _, err := svcs.Agents.CreateAgent(ctx, org.ID, "ci", meshdb.RoleMember, "ci", nil, owner.ID)
		require.NoError(t, err)
		_, err = svcs.Orgs.CreateInvitation(ctx, org.ID, owner.ID, "dave@example.com", meshdb.RoleMember)
		require.NoError(t, err)
	})
}
