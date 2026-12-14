package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A node is given a name in Headscale and here; its hostname, the cluster's
// name for it, never changes.
func TestRenameNode(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	n := meshdb.Node{OrganizationID: e.org.ID, Name: "d2-2-host", TailscaleIP: "100.64.0.4", HeadscaleID: "4", K3sRole: meshdb.K3sRoleAgent}
	require.NoError(t, e.db.Create(&n).Error)
	e.node(t, "builder", "100.64.0.5", "")
	e.hs.set(func(f *fakeHeadscale) {
		f.peers["4"] = "100.64.0.4"
		f.peers["9"] = "100.64.0.9" // a machine Headscale already calls node-1
		f.renamed = map[string]string{"4": "d2-2-host", "9": "node-1"}
	})

	for _, bad := range []string{"Node-1", "-node", "node-", "node_1", "a.b", strings.Repeat("a", 64)} {
		_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: bad})
		assert.ErrorIs(t, err, service.ErrNodeNameInvalid, "%q", bad)
	}
	_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "builder"})
	assert.ErrorIs(t, err, service.ErrNodeNameTaken)

	_, err = e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "node-1"})
	assert.ErrorIs(t, err, service.ErrNodeNameOnMesh, "a name Headscale gave another machine is taken")
	kept, _ := e.exists(t, n.ID)
	assert.Empty(t, kept.DisplayName, "a name the mesh refused changes nothing")

	e.hs.set(func(f *fakeHeadscale) { delete(f.peers, "9"); delete(f.renamed, "9") })
	got, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "node-1"})
	require.NoError(t, err)
	assert.Equal(t, "node-1", got.DisplayName)
	assert.Equal(t, "node-1", got.Label())
	assert.Equal(t, "d2-2-host", got.Name, "its hostname, the cluster's name for it, stays")
	e.hs.set(func(f *fakeHeadscale) { assert.Equal(t, "node-1", f.renamed["4"]) })

	// A node Headscale does not know is renamed here alone.
	other, err := e.svcs.Nodes.Register(ctx, e.org.ID, "fresh", "100.64.0.6")
	require.NoError(t, err)
	got, err = e.svcs.Nodes.Update(ctx, other.ID, service.UpdateNodeInput{DisplayName: "fresh-2"})
	require.NoError(t, err)
	assert.Equal(t, "fresh-2", got.DisplayName)
	assert.Equal(t, "fresh", got.Name)
}

// The edges of a rename: what is a change, what the rule lets through, which
// peer is renamed, and what Headscale decides for the whole install.
func TestRenameNodeEdges(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	// Its stored peer ID is stale: the machine joined again and is peer 12 now.
	n := meshdb.Node{OrganizationID: e.org.ID, Name: "host-7", DisplayName: "worker", TailscaleIP: "100.64.0.7", HeadscaleID: "7", K3sRole: meshdb.K3sRoleAgent}
	require.NoError(t, e.db.Create(&n).Error)
	e.hs.set(func(f *fakeHeadscale) {
		f.peers["12"] = "100.64.0.7"
		f.renamed = map[string]string{"12": "worker"}
	})
	given := func() (name string, calls int) {
		e.hs.set(func(f *fakeHeadscale) { name, calls = f.renamed["12"], f.renames })
		return
	}

	// No change: nothing reaches Headscale.
	_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "worker"})
	require.NoError(t, err)
	_, err = e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{})
	require.NoError(t, err, "an empty name is no change")
	_, calls := given()
	assert.Zero(t, calls, "an unchanged name is not sent to the mesh")

	// The API takes the name as given: the console trims and lowercases.
	for _, bad := range []string{" worker-2", "worker-2 ", "WORKER", "nœud", "a--b-", strings.Repeat("a", 64)} {
		_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: bad})
		assert.ErrorIs(t, err, service.ErrNodeNameInvalid, "%q", bad)
	}
	for _, ok := range []string{"1", "a--b", strings.Repeat("a", 63), "host-7"} {
		_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: ok})
		require.NoError(t, err, "%q", ok)
		name, _ := given()
		assert.Equal(t, ok, name, "the peer at its mesh address is renamed")
	}
	kept, _ := e.exists(t, n.ID)
	assert.Equal(t, "12", kept.HeadscaleID, "and its stale peer ID is repaired")

	// A retry after Headscale took the name but the save here did not: nothing
	// to ask Headscale again.
	e.hs.set(func(f *fakeHeadscale) { f.renamed["12"] = "retried" })
	_, before := given()
	got, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "retried"})
	require.NoError(t, err)
	assert.Equal(t, "retried", got.DisplayName)
	_, after := given()
	assert.Equal(t, before, after, "a name the peer already has is not sent again")

	// Another organisation's node may share a name here, but not on the mesh
	// when Headscale already gave it out: its names cover the whole install.
	other := meshdb.Organization{Name: "other", Slug: "other"}
	require.NoError(t, e.db.Create(&other).Error)
	require.NoError(t, e.db.Create(&meshdb.Node{OrganizationID: other.ID, Name: "elsewhere", TailscaleIP: "100.64.0.70"}).Error)
	_, err = e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "elsewhere"})
	require.NoError(t, err, "no peer holds that name")
	require.NoError(t, e.db.Create(&meshdb.Node{OrganizationID: other.ID, Name: "shared", TailscaleIP: "100.64.0.71", HeadscaleID: "71"}).Error)
	e.hs.set(func(f *fakeHeadscale) { f.peers["71"] = "100.64.0.71"; f.renamed["71"] = "shared" })
	_, err = e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "shared"})
	assert.ErrorIs(t, err, service.ErrNodeNameOnMesh)

	// Headscale unreachable: refused, and nothing changes here.
	e.hs.set(func(f *fakeHeadscale) { f.down = true })
	_, err = e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "later"})
	assert.ErrorIs(t, err, service.ErrMeshRename)
	kept, _ = e.exists(t, n.ID)
	assert.Equal(t, "elsewhere", kept.DisplayName)
	assert.Equal(t, "host-7", kept.Name, "no rename ever touches the hostname")
}

// Headscale took the new name but the save here failed: the mesh is given
// its old name back, so the two never disagree.
func TestRenameNodeUndoesTheMeshWhenTheSaveFails(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	n := meshdb.Node{OrganizationID: e.org.ID, Name: "worker", TailscaleIP: "100.64.0.8", HeadscaleID: "8", K3sRole: meshdb.K3sRoleAgent}
	require.NoError(t, e.db.Create(&n).Error)
	e.hs.set(func(f *fakeHeadscale) { f.peers["8"] = "100.64.0.8"; f.renamed = map[string]string{"8": "worker"} })
	require.NoError(t, e.db.Callback().Update().Before("gorm:update").Register("test:fail-node-save", func(tx *gorm.DB) {
		if tx.Statement.Table == "nodes" {
			_ = tx.AddError(errors.New("disk full"))
		}
	}))

	_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "builder"})
	require.ErrorContains(t, err, "disk full")
	var given string
	e.hs.set(func(f *fakeHeadscale) { given = f.renamed["8"] })
	assert.Equal(t, "worker", given, "the mesh has its old name back")
}

// An admin writes any mesh address on a node they register. Claiming another
// organisation's machine that way must not let them rename its peer, whether
// it is found by address or by an ID linked from it.
func TestRenameNodeNeverTouchesAPeerAnotherNodeClaims(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	victim := meshdb.Node{OrganizationID: e.org.ID, Name: "their-box", TailscaleIP: "100.64.0.20", HeadscaleID: "20"}
	require.NoError(t, e.db.Create(&victim).Error)
	e.hs.set(func(f *fakeHeadscale) {
		f.peers["20"] = "100.64.0.20"
		f.renamed = map[string]string{"20": "their-box"}
	})

	attacker := meshdb.Organization{Name: "attacker", Slug: "attacker"}
	require.NoError(t, e.db.Create(&attacker).Error)
	byIP := meshdb.Node{OrganizationID: attacker.ID, Name: "claim", TailscaleIP: "100.64.0.20"}
	byID := meshdb.Node{OrganizationID: attacker.ID, Name: "linked", TailscaleIP: "100.64.0.21", HeadscaleID: "20"}
	require.NoError(t, e.db.Create(&byIP).Error)
	require.NoError(t, e.db.Create(&byID).Error)

	for _, n := range []meshdb.Node{byIP, byID} {
		_, err := e.svcs.Nodes.Update(ctx, n.ID, service.UpdateNodeInput{DisplayName: "pwned"})
		assert.ErrorIs(t, err, service.ErrMeshPeerClaimed, n.Name)
	}
	var given string
	e.hs.set(func(f *fakeHeadscale) { given = f.renamed["20"] })
	assert.Equal(t, "their-box", given, "the other organisation's machine keeps its name")
}
