package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// computerLimit allows a project as many computers as max, counting the
// machines joined to it, as an edition's plan would.
type computerLimit struct {
	db    *gorm.DB
	max   int64
	asked []service.ProjectQuota
}

var errNoRoom = errors.New("this space holds all the computers its plan allows")

func (c *computerLimit) CheckProjectQuota(ctx context.Context, q service.ProjectQuota) error {
	c.asked = append(c.asked, q)
	if q.Kind != service.QuotaComputer {
		return nil
	}
	var n int64
	if err := c.db.Model(&meshdb.Node{}).Where("project_id = ?", q.ProjectID).Count(&n).Error; err != nil {
		return err
	}
	if n >= c.max {
		return errNoRoom
	}
	return nil
}

func (c *computerLimit) StorageDefault(_ context.Context, _ uuid.UUID, fallback int) int {
	return fallback
}

func seedSpace(t *testing.T, db *gorm.DB, orgID uuid.UUID, slug string) (meshdb.Project, meshdb.Project) {
	t.Helper()
	p := meshdb.Project{OrganizationID: orgID, Name: slug, Slug: slug}
	require.NoError(t, db.Create(&p).Error)
	staging := meshdb.Project{OrganizationID: orgID, Name: slug, Slug: slug + "-staging",
		ParentProjectID: &p.ID, EnvName: "staging", EnvLevel: 1}
	require.NoError(t, db.Create(&staging).Error)
	return p, staging
}

// A computer joined from any level of a project belongs to the project
// itself, is its owner's, and is on the network only.
func TestAComputerJoinsTheProjectItsTokenWasMintedFor(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	svcs := newServices(db)
	orgID := seedOrg(t, db, "pool", nil)
	noor := meshdb.User{Username: "noor", Email: "noor@example.test"}
	require.NoError(t, db.Create(&noor).Error)
	space, staging := seedSpace(t, db, orgID, "noor")

	tok, row, err := svcs.Nodes.CreateProjectJoinToken(ctx, staging.ID, noor.ID, "Noor's MacBook", nil)
	require.NoError(t, err)
	require.NotNil(t, row.ProjectID)
	assert.Equal(t, space.ID, *row.ProjectID, "the project itself, not the level")
	assert.Equal(t, meshdb.MeshRoleMesh, row.MeshRole)
	assert.Equal(t, orgID, row.OrganizationID)
	require.NotNil(t, row.ExpiresAt, "a member's token expires like any other")

	// Linux asking for nothing would default to a cluster role; this token
	// makes it mesh-only.
	node, _, err := svcs.Nodes.RegisterWithProvisioningToken(ctx, tok, "noor-pc", "100.64.0.41", "", "")
	require.NoError(t, err)
	assert.Equal(t, meshdb.MeshRoleMesh, node.MeshRole)
	require.NotNil(t, node.ProjectID)
	assert.Equal(t, space.ID, *node.ProjectID)
	require.NotNil(t, node.OwnerID)
	assert.Equal(t, noor.ID, *node.OwnerID)

	var stored meshdb.Node
	require.NoError(t, db.First(&stored, "id = ?", node.ID).Error)
	require.NotNil(t, stored.ProjectID)
	assert.Equal(t, space.ID, *stored.ProjectID)
	assert.True(t, stored.NeedsReview)
}

// The machine asks for its role; a project's token, or one minted for the
// network only, decides it. A cluster role is refused before the token is
// spent, so the same token still joins the computer properly afterwards.
func TestANetworkOnlyTokenNeverPutsAMachineInTheCluster(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	svcs := newServices(db)
	orgID := seedOrg(t, db, "pool", nil)
	noor := meshdb.User{Username: "noor", Email: "noor@example.test"}
	require.NoError(t, db.Create(&noor).Error)
	space, _ := seedSpace(t, db, orgID, "noor")

	tok, _, err := svcs.Nodes.CreateProjectJoinToken(ctx, space.ID, noor.ID, "laptop", nil)
	require.NoError(t, err)
	orgTok, _, err := svcs.Nodes.CreateProvisioningTokenBy(ctx, orgID, &noor.ID, "desk", nil, meshdb.MeshRoleMesh)
	require.NoError(t, err)

	for _, role := range []meshdb.MeshRole{meshdb.MeshRoleWorkloadBuilder, meshdb.MeshRoleWorkload, meshdb.MeshRoleBuilder} {
		_, _, err := svcs.Nodes.RegisterWithProvisioningToken(ctx, tok, "noor-pc", "100.64.0.41", role, "")
		require.ErrorIs(t, err, service.ErrProjectJoinMeshOnly, role)
		_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, orgTok, "noor-desk", "100.64.0.42", role, "")
		require.ErrorIs(t, err, service.ErrProjectJoinMeshOnly, role)
	}
	_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, tok, "noor-pc", "100.64.0.41", "", "",
		&service.ClusterAgentRegistration{CertPEM: "x", Token: "y", Port: 1})
	require.Error(t, err, "nor as a cluster agent")

	var n int64
	db.Model(&meshdb.Node{}).Where("organization_id = ?", orgID).Count(&n)
	assert.Zero(t, n)

	node, _, err := svcs.Nodes.RegisterWithProvisioningToken(ctx, tok, "noor-pc", "100.64.0.41", meshdb.MeshRoleMesh, meshdb.NodeOSDarwin)
	require.NoError(t, err)
	assert.Equal(t, meshdb.MeshRoleMesh, node.MeshRole)
	desk, _, err := svcs.Nodes.RegisterWithProvisioningToken(ctx, orgTok, "noor-desk", "100.64.0.42", "", meshdb.NodeOSLinux)
	require.NoError(t, err)
	assert.Equal(t, meshdb.MeshRoleMesh, desk.MeshRole, "a machine that asks for nothing")
}

// A project's limit is asked when the token is minted and again when the
// computer joins, so two tokens minted while there was room still let one
// computer in.
func TestAProjectsLimitCountsItsComputers(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	svcs := newServices(db)
	limit := &computerLimit{db: db, max: 1}
	defer service.UseProjectQuotaCheckersForTest(limit)()
	orgID := seedOrg(t, db, "pool", nil)
	noor := meshdb.User{Username: "noor", Email: "noor@example.test"}
	require.NoError(t, db.Create(&noor).Error)
	space, staging := seedSpace(t, db, orgID, "noor")
	kai, _ := seedSpace(t, db, orgID, "kai")

	first, _, err := svcs.Nodes.CreateProjectJoinToken(ctx, space.ID, noor.ID, "mac", nil)
	require.NoError(t, err)
	second, _, err := svcs.Nodes.CreateProjectJoinToken(ctx, staging.ID, noor.ID, "pc", nil)
	require.NoError(t, err)

	_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, first, "noor-mac", "100.64.0.41", "", meshdb.NodeOSDarwin)
	require.NoError(t, err)
	_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, second, "noor-pc", "100.64.0.42", "", "")
	require.ErrorIs(t, err, errNoRoom, "the limit holds at joining")
	_, _, err = svcs.Nodes.CreateProjectJoinToken(ctx, space.ID, noor.ID, "another", nil)
	require.ErrorIs(t, err, errNoRoom, "and at minting")

	// Another project's room is its own.
	_, _, err = svcs.Nodes.CreateProjectJoinToken(ctx, kai.ID, noor.ID, "kai's", nil)
	require.NoError(t, err)

	for _, q := range limit.asked {
		if q.Kind == service.QuotaComputer {
			assert.NotEqual(t, staging.ID, q.ProjectID, "limits are kept on the project, never a level")
			assert.Equal(t, orgID, q.OrganizationID)
		}
	}

	// A token for the organisation is no project's and is not counted.
	org, _, err := svcs.Nodes.CreateProvisioningTokenBy(ctx, orgID, &noor.ID, "org", nil, meshdb.MeshRoleMesh)
	require.NoError(t, err)
	node, _, err := svcs.Nodes.RegisterWithProvisioningToken(ctx, org, "office", "100.64.0.43", "", meshdb.NodeOSDarwin)
	require.NoError(t, err)
	assert.Nil(t, node.ProjectID)
}

// Deleting a project leaves its computers with their owners, as machines of
// the organisation's, and drops the tokens no machine used.
func TestDeletingAProjectReleasesItsComputers(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	svcs := newServices(db)
	orgID := seedOrg(t, db, "pool", nil)
	noor := meshdb.User{Username: "noor", Email: "noor@example.test"}
	require.NoError(t, db.Create(&noor).Error)
	space := meshdb.Project{OrganizationID: orgID, Name: "noor", Slug: "noor"}
	require.NoError(t, db.Create(&space).Error)

	used, _, err := svcs.Nodes.CreateProjectJoinToken(ctx, space.ID, noor.ID, "mac", nil)
	require.NoError(t, err)
	unused, _, err := svcs.Nodes.CreateProjectJoinToken(ctx, space.ID, noor.ID, "pc", nil)
	require.NoError(t, err)
	node, _, err := svcs.Nodes.RegisterWithProvisioningToken(ctx, used, "noor-mac", "100.64.0.41", "", meshdb.NodeOSDarwin)
	require.NoError(t, err)

	require.NoError(t, svcs.Projects.Delete(ctx, space.ID))

	var after meshdb.Node
	require.NoError(t, db.First(&after, "id = ?", node.ID).Error)
	assert.Nil(t, after.ProjectID)
	require.NotNil(t, after.OwnerID)
	assert.Equal(t, noor.ID, *after.OwnerID)

	_, _, err = svcs.Nodes.RegisterWithProvisioningToken(ctx, unused, "noor-pc", "100.64.0.42", "", "")
	require.Error(t, err, "a token for a deleted project joins nothing")
}
