package service_test

import (
	"context"
	"maps"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A node's stored status follows its mesh peer: a server whose peer has left
// reads offline, an agent whose peer is connected reads online, and a row that
// never joined the mesh keeps what it was given.
func TestNodeStatusFollowsTheMesh(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)

	edge := meshdb.Node{OrganizationID: e.org.ID, Name: "edge", TailscaleIP: "100.64.0.2", HeadscaleID: "2",
		K3sRole: meshdb.K3sRoleServer, Status: meshdb.NodeOnline}
	worker := meshdb.Node{OrganizationID: e.org.ID, Name: "worker", TailscaleIP: "100.64.0.3",
		K3sRole: meshdb.K3sRoleAgent, Status: meshdb.NodeOffline}
	unlinked := meshdb.Node{OrganizationID: e.org.ID, Name: "unlinked", TailscaleIP: "100.64.0.9",
		K3sRole: meshdb.K3sRoleAgent, Status: meshdb.NodeOnline}
	for _, n := range []*meshdb.Node{&edge, &worker, &unlinked} {
		require.NoError(t, e.db.Create(n).Error)
	}
	e.hs.set(func(f *fakeHeadscale) {
		f.peers["2"] = "100.64.0.2"
		f.peers["3"] = "100.64.0.3"
		f.online = map[string]bool{"2": false, "3": true}
	})

	e.svcs.Nodes.CheckOnlineForTest(ctx)

	status := func(n meshdb.Node) meshdb.NodeStatus {
		stored, ok := e.exists(t, n.ID)
		require.True(t, ok)
		return stored.Status
	}
	assert.Equal(t, meshdb.NodeOffline, status(edge), "a server whose peer left reads offline")
	assert.Equal(t, meshdb.NodeOnline, status(worker), "a connected agent reads online")
	assert.Equal(t, meshdb.NodeOnline, status(unlinked), "a row never on the mesh is left as it was")

	e.hs.set(func(f *fakeHeadscale) { f.online["2"] = true })
	e.svcs.Nodes.CheckOnlineForTest(ctx)
	assert.Equal(t, meshdb.NodeOnline, status(edge), "back on the mesh, back online")
}

// A node given a name keeps it on the mesh: the monitor gives it back to the
// node's peer on every pass, whether the machine joined again (a new peer,
// found by its mesh address) or registered again (a new peer already linked),
// until Headscale takes it. A peer whose machine is not the node's is left as
// it is.
func TestTheMonitorKeepsTheGivenNameOnTheMesh(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	relinked := meshdb.Node{OrganizationID: e.org.ID, Name: "d2-2-host", DisplayName: "node-1",
		TailscaleIP: "100.64.0.4", HeadscaleID: "4", K3sRole: meshdb.K3sRoleAgent}
	registered := meshdb.Node{OrganizationID: e.org.ID, Name: "edge-host", DisplayName: "edge-paris",
		TailscaleIP: "100.64.0.6", HeadscaleID: "16", K3sRole: meshdb.K3sRoleServer}
	plain := meshdb.Node{OrganizationID: e.org.ID, Name: "builder", TailscaleIP: "100.64.0.5", HeadscaleID: "5", K3sRole: meshdb.K3sRoleAgent}
	stale := meshdb.Node{OrganizationID: e.org.ID, Name: "old-box", DisplayName: "old-1",
		TailscaleIP: "100.64.0.7", HeadscaleID: "7", K3sRole: meshdb.K3sRoleAgent}
	for _, n := range []*meshdb.Node{&relinked, &registered, &plain, &stale} {
		require.NoError(t, e.db.Create(n).Error)
	}
	e.hs.set(func(f *fakeHeadscale) {
		f.peers["14"] = "100.64.0.4" // joined again: peer 4 is gone
		f.peers["16"] = "100.64.0.6" // registered again, linked at once
		f.peers["15"] = "100.64.0.5"
		f.peers["17"] = "100.64.0.7" // old-box's address, now another machine's
		f.renamed = map[string]string{"14": "d2-2-host", "16": "edge-host", "15": "builder", "17": "laptop"}
		f.hostnames = map[string]string{"14": "d2-2-host", "16": "edge-host", "15": "builder", "17": "laptop"}
		f.failRenames = 1 // the first rename of the pass is refused
	})
	given := func() (map[string]string, int) {
		var names map[string]string
		var calls int
		e.hs.set(func(f *fakeHeadscale) { names, calls = maps.Clone(f.renamed), f.renames })
		return names, calls
	}

	e.svcs.Nodes.CheckOnlineForTest(ctx)
	e.svcs.Nodes.CheckOnlineForTest(ctx) // retries what was refused
	names, calls := given()
	assert.Equal(t, "node-1", names["14"], "a machine that joined again gets its name back")
	assert.Equal(t, "edge-paris", names["16"], "so does one that registered again")
	assert.Equal(t, "builder", names["15"], "a node with no given name keeps its hostname")
	assert.Equal(t, "laptop", names["17"], "a peer whose machine is not the node's keeps its name")
	assert.Equal(t, 3, calls, "two renames, one of them retried")

	e.svcs.Nodes.CheckOnlineForTest(ctx)
	_, again := given()
	assert.Equal(t, calls, again, "a peer with its name is not renamed again")
}

// A rename made in the console while the monitor's pass runs is not undone:
// the monitor names the peer after the node as it is now, not as it read it.
func TestTheMonitorDoesNotUndoARenameMadeDuringItsPass(t *testing.T) {
	ctx := context.Background()
	e := setupRemoval(t)
	read := meshdb.Node{OrganizationID: e.org.ID, Name: "d2-2-host", DisplayName: "node-1",
		TailscaleIP: "100.64.0.4", HeadscaleID: "4", K3sRole: meshdb.K3sRoleAgent}
	require.NoError(t, e.db.Create(&read).Error)
	require.NoError(t, e.db.Model(&meshdb.Node{}).Where("id = ?", read.ID).Update("display_name", "node-2").Error)
	e.hs.set(func(f *fakeHeadscale) {
		f.peers["4"] = "100.64.0.4"
		f.renamed = map[string]string{"4": "node-2"}
		f.hostnames = map[string]string{"4": "d2-2-host"}
	})

	e.svcs.Nodes.KeepGivenNameForTest(ctx, read, service.HeadscaleNode{ID: "4", Name: "d2-2-host", GivenName: "node-2", IPAddresses: []string{"100.64.0.4"}})

	var name string
	var calls int
	e.hs.set(func(f *fakeHeadscale) { name, calls = f.renamed["4"], f.renames })
	assert.Equal(t, "node-2", name)
	assert.Zero(t, calls)
}
