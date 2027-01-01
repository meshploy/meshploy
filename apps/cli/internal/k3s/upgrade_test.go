package k3s

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	older = "v1.37.3+k3s1"
	newer = "v1.37.4+k3s1"
	minor = "v1.38.1+k3s1"
)

// fakeCluster is a cluster in memory. broken names what fails on the new
// release: "server", or a machine.
type fakeCluster struct {
	t        *testing.T
	nodes    []Node
	apps     map[string]int
	broken   string
	did      []string
	silent   int // how many times the cluster does not answer first
	appsNow  map[string]int
	noPod    bool   // no pod starts once the server moved
	stuck    bool   // the server cannot go back
	appArmor bool   // machines apply AppArmor
	saved    *State // the last state on disk, when a test follows it
}

func newFake(t *testing.T, version string, workers ...string) *fakeCluster {
	c := &fakeCluster{t: t, apps: map[string]int{"shop/web": 2, "shop/down": 0}}
	c.nodes = []Node{{Name: "gateway", Server: true, Ready: true, Version: version}}
	for _, w := range workers {
		c.nodes = append(c.nodes, Node{Name: w, Ready: true, Version: version})
	}
	return c
}

func (c *fakeCluster) node(name string) *Node {
	for i := range c.nodes {
		if c.nodes[i].Name == name {
			return &c.nodes[i]
		}
	}
	c.t.Fatalf("no node %s", name)
	return nil
}

// set moves a machine, holding Kubernetes' rule: none newer than the server.
func (c *fakeCluster) set(name, version string) {
	n := c.node(name)
	n.Version, n.Ready, n.Runtime, n.BootID = version, true, "containerd of "+version, "boot-1"
	for _, other := range c.nodes {
		if other.Ready && Compare(other.Version, c.nodes[0].Version) > 0 {
			c.t.Errorf("%s runs %s, newer than the server's %s", other.Name, other.Version, c.nodes[0].Version)
		}
	}
}

func (c *fakeCluster) Nodes() ([]Node, error) {
	if c.silent > 0 {
		c.silent--
		return nil, errors.New("connection refused")
	}
	return append([]Node{}, c.nodes...), nil
}
func (c *fakeCluster) Apps() (map[string]int, error) {
	if c.appsNow != nil && c.nodes[0].Version != older {
		return c.appsNow, nil
	}
	return c.apps, nil
}
func (c *fakeCluster) Probe() error {
	if c.noPod && c.nodes[0].Version != older {
		return errors.New("no address for kubernetes.default")
	}
	return nil
}
func (c *fakeCluster) SwapServer(r Release) (bool, error) {
	if c.saved != nil {
		assert.True(c.t, c.saved.ServerMoved, "on disk before the server moves")
	}
	c.did = append(c.did, "server to "+r.K3s)
	c.set("gateway", r.K3s)
	if c.broken == "server" {
		c.node("gateway").Ready = false
	}
	return true, nil
}
func (c *fakeCluster) RevertServer(from string, database bool) error {
	if c.stuck {
		return errors.New("no copy of " + from + " to go back to")
	}
	step := "server back"
	if database {
		step += " with its database"
	}
	c.did = append(c.did, step)
	c.set("gateway", from)
	return nil
}
func (c *fakeCluster) SwapNode(name string, r Release) (bool, error) {
	if c.saved != nil {
		one := c.saved.CatchUp
		assert.True(c.t, slices.Contains(c.saved.Moved, name) || one != nil && one.Machine == name, "on disk before %s moves", name)
		assert.Equal(c.t, Running, c.saved.State)
	}
	c.did = append(c.did, name+" to "+r.K3s)
	c.set(name, r.K3s)
	if c.broken == name {
		c.node(name).Ready = false
	}
	return c.appArmor, nil
}
func (c *fakeCluster) KeepNode(name string) error { c.did = append(c.did, name+" kept"); return nil }
func (c *fakeCluster) RevertNode(name, to string) error {
	if c.silent > 0 {
		return errors.New("connection refused")
	}
	if c.broken == name {
		c.set(name, to) // by itself
		c.did = append(c.did, name+" back")
		return errors.New("it lost the cluster")
	}
	c.did = append(c.did, name+" back")
	c.set(name, to)
	return nil
}

func run(c *fakeCluster, to string) (*State, error) {
	st := &State{}
	c.saved = &State{}
	u := Upgrader{Cluster: c, Save: func(s State) { *c.saved = s }, Tries: 2}
	return st, u.Upgrade(st, Release{K3s: to})
}

func TestUpgradeServerThenMachines(t *testing.T) {
	c := newFake(t, older, "a", "b", "off")
	c.node("off").Ready = false
	st, err := run(c, newer)
	require.NoError(t, err)
	assert.Equal(t, []string{"server to " + newer, "a to " + newer, "a kept", "b to " + newer, "b kept"}, c.did)
	assert.Equal(t, Succeeded, st.State)
	assert.Equal(t, []string{"off"}, st.Skipped, "a machine that is off is left for its return")
	assert.Contains(t, st.Reboot, "gateway", "its containerd changed under AppArmor")
	assert.NotContains(t, st.Reboot, "a")
}

func TestAMachineThatFailsTakesEverythingBack(t *testing.T) {
	c := newFake(t, older, "a", "b", "c")
	c.broken = "b"
	st, err := run(c, newer)
	require.Error(t, err)
	assert.Equal(t, []string{"server to " + newer, "a to " + newer, "a kept", "b to " + newer,
		"b back", "a back", "server back"}, c.did, "the machines first: none may be newer than the server")
	assert.Equal(t, Failed, st.State)
	assert.True(t, st.RolledBack)
	assert.Equal(t, "b", st.FailedOn)
}

func TestAMachineGoesBackToWhatItRan(t *testing.T) {
	c := newFake(t, older, "behind", "b", "off")
	c.node("behind").Version, c.node("off").Ready = "v1.36.8+k3s1", false
	c.broken = "b"
	st := &State{Skipped: []string{"behind", "gone"}}
	u := Upgrader{Cluster: c, Save: func(State) {}, Tries: 2}
	require.Error(t, u.Upgrade(st, Release{K3s: newer}))
	assert.True(t, st.RolledBack)
	assert.Equal(t, "v1.36.8+k3s1", c.node("behind").Version)
	assert.Equal(t, []string{"behind", "off"}, st.Skipped, "both still have to catch up")
}

func TestAServerThatFailsGoesBackAndNoMachineIsTouched(t *testing.T) {
	c := newFake(t, older, "a")
	c.broken = "server"
	_, err := run(c, minor)
	require.Error(t, err)
	assert.Equal(t, []string{"server to " + minor, "server back with its database"}, c.did,
		"another minor needs the database it had")
}

func TestAnAppThatStoppedTakesEverythingBack(t *testing.T) {
	c := newFake(t, older)
	c.appsNow = map[string]int{"shop/web": 1, "shop/down": 0}
	st, err := run(c, newer)
	require.Error(t, err)
	assert.Contains(t, st.Error, "shop/web")
	assert.NotContains(t, st.Error, "shop/down", "it was down before")
	assert.True(t, st.RolledBack)
}

func TestAnInterruptedUpgradeIsTakenBack(t *testing.T) {
	c := newFake(t, newer, "a", "b")
	c.node("b").Version = older
	c.silent = 1 // its k3s is still starting
	st := &State{State: Running, From: older, To: newer, ServerMoved: true, Moved: []string{"a"}}
	u := Upgrader{Cluster: c, Save: func(State) {}, Tries: 2}
	require.Error(t, u.TakeBack(st, errors.New("the server restarted during the upgrade")))
	assert.Equal(t, []string{"a back", "server back"}, c.did)
	assert.True(t, st.RolledBack)
	assert.Equal(t, Failed, st.State)
}

func TestARebootClearsItsNotice(t *testing.T) {
	st := State{Reboot: map[string]string{"a": "boot-1", "b": "boot-1", "gone": "boot-1"}}
	assert.Equal(t, []string{"a"}, NeedsReboot(st, []Node{{Name: "a", BootID: "boot-1"}, {Name: "b", BootID: "boot-2"}}))
}

func TestAMachineThatWasOffCatchesUpAlone(t *testing.T) {
	c := newFake(t, newer, "late")
	c.node("late").Version = older
	c.broken = "late"
	st := &State{State: Succeeded, From: older, To: newer, ServerMoved: true, Skipped: []string{"late", "off"}}
	c.saved = &State{}
	u := Upgrader{Cluster: c, Save: func(s State) { *c.saved = s }, Tries: 2}
	BeginCatchUp(st, "late", older)
	require.Error(t, u.CatchUp(st, *c.node("late"), Release{K3s: newer}))
	assert.Equal(t, []string{"late to " + newer, "late back"}, c.did, "the server stays where it is")
	assert.Equal(t, Succeeded, st.State)
	assert.Equal(t, "late", st.FailedOn)
	assert.Equal(t, []string{"late", "off"}, st.Skipped, "it is still behind")

	assert.Nil(t, st.CatchUp)

	c.did, c.broken = nil, ""
	BeginCatchUp(st, "late", older)
	require.NoError(t, u.CatchUp(st, *c.node("late"), Release{K3s: newer}))
	assert.Equal(t, []string{"late to " + newer, "late kept"}, c.did)
	assert.Equal(t, []string{"off"}, st.Skipped)
	assert.Empty(t, st.Error)
}

func TestARestartStillDueOutlivesTheNextUpgrade(t *testing.T) {
	due := map[string]string{"off": "boot-1", "restarted": "boot-0", "gone": "boot-1"}
	for _, broken := range []string{"", "server"} {
		c := newFake(t, older, "off", "restarted")
		c.node("off").Ready, c.node("off").BootID, c.node("restarted").BootID = false, "boot-1", "boot-1"
		c.broken = broken
		st := &State{Reboot: maps.Clone(due)}
		u := Upgrader{Cluster: c, Save: func(State) {}, Tries: 2}
		err := u.Upgrade(st, Release{K3s: newer})
		if broken == "" {
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"off": "boot-1", "gateway": "boot-1"}, st.Reboot)
		} else {
			require.Error(t, err)
			assert.Equal(t, map[string]string{"off": "boot-1"}, st.Reboot, "the server is back on what it ran")
		}
	}
}

func TestAServerThatCannotGoBackIsSaidSo(t *testing.T) {
	c := newFake(t, older, "a")
	c.broken, c.stuck = "a", true
	st, err := run(c, newer)
	require.Error(t, err)
	assert.False(t, st.RolledBack)
	assert.Contains(t, st.Error, "a: not ready on "+newer)
	assert.Contains(t, st.Error, "the server did not go back: no copy of "+older)
	assert.False(t, st.Stranded, "a patch goes back without the database")
}

func TestAServerLeftOnAnotherMinorIsStranded(t *testing.T) {
	const minor = "v1.36.8+k3s1"
	for _, c := range []struct {
		name, broken    string
		stuck, stranded bool
	}{{"moved", "", false, false}, {"went back", "a", false, false}, {"could not", "a", true, true}} {
		cluster := newFake(t, minor, "a")
		cluster.broken, cluster.stuck = c.broken, c.stuck
		st, _ := run(cluster, newer)
		assert.Equal(t, c.stranded, st.Stranded, c.name)
	}
}

func TestAClusterThatStartsNoPodGoesBack(t *testing.T) {
	c := newFake(t, older, "a")
	c.noPod = true
	st, err := run(c, newer)
	require.Error(t, err)
	assert.Contains(t, st.Error, "a test pod did not run")
	assert.Equal(t, []string{"server to " + newer, "server back"}, c.did, "no machine follows")
}

func TestACatchUpCutShortOnlyTakesItsMachineBack(t *testing.T) {
	c := newFake(t, newer, "late", "other")
	st := &State{State: Succeeded, From: older, To: newer, ServerMoved: true, Moved: []string{"other"},
		Skipped: []string{"late"}, Reboot: map[string]string{"late": "boot-0", "gateway": "boot-1"}}
	BeginCatchUp(st, "late", older)
	st.Reboot["late"] = "boot-1"
	c.silent = 1
	u := Upgrader{Cluster: c, Save: func(State) {}, Tries: 2}
	require.Error(t, u.TakeBack(st, errors.New("the upgrade was interrupted")))
	assert.Equal(t, []string{"late back"}, c.did)
	assert.Equal(t, Succeeded, st.State)
	assert.False(t, st.RolledBack, "the upgrade itself stands")
	assert.Equal(t, map[string]string{"late": "boot-0", "gateway": "boot-1"}, st.Reboot)
}

func TestACatchUpThatFailsAsksForNoRestart(t *testing.T) {
	c := newFake(t, newer, "late")
	c.node("late").Version = older
	c.appArmor, c.noPod = true, true
	st := &State{State: Succeeded, From: older, To: newer}
	BeginCatchUp(st, "late", older)
	u := Upgrader{Cluster: c, Save: func(State) {}, Tries: 2}
	require.Error(t, u.CatchUp(st, *c.node("late"), Release{K3s: newer}))
	assert.Empty(t, st.Reboot)
}

// A machine undoes its own upgrade after eleven minutes: waiting for it must
// not take longer, however slow the cluster is to answer.
func TestASlowClusterDoesNotStretchTheWait(t *testing.T) {
	asked := 0
	u := Upgrader{Tries: 10, Wait: 20 * time.Millisecond}
	require.Error(t, u.until(func() error {
		asked++
		time.Sleep(60 * time.Millisecond)
		return errors.New("not ready")
	}))
	assert.LessOrEqual(t, asked, 4)
}

type withoutNode struct{ *fakeCluster }

func (withoutNode) RevertNode(string, string) error { return errors.New("not found") }

// Removed from the cluster, a machine has nothing left to take back: it must
// not hold back every upgrade after.
func TestAMachineRemovedSinceDoesNotKeepTheRestFromGoingBack(t *testing.T) {
	c := newFake(t, newer)
	st := &State{State: Running, From: older, To: newer, ServerMoved: true, Moved: []string{"removed"}}
	u := Upgrader{Cluster: withoutNode{c}, Save: func(State) {}, Tries: 2}
	require.Error(t, u.TakeBack(st, errors.New("no")))
	assert.True(t, st.RolledBack)
	assert.Equal(t, []string{"server back"}, c.did)
}
