package k3s

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/meshploy/packages/hostagent"
)

// What an upgrade's state can be.
const (
	Running   = hostagent.RequestRunning
	Succeeded = hostagent.RequestSucceeded
	Failed    = hostagent.RequestFailed
)

// State is one upgrade, as it is written to disk.
type State = hostagent.K3sRun

// errGone is a machine that was removed from the cluster.
var errGone = errors.New("no longer in the cluster")

// NeedsReboot names the machines st asked to restart that have not since.
func NeedsReboot(st State, nodes []Node) []string {
	var names []string
	for _, n := range nodes {
		if boot := st.Reboot[n.Name]; boot != "" && boot == n.BootID {
			names = append(names, n.Name)
		}
	}
	return names
}

// Node is one machine of the cluster.
type Node struct {
	Name    string
	Server  bool
	Ready   bool
	Version string
	Runtime string
	BootID  string
}

// Server is the cluster's server among nodes.
func Server(nodes []Node) (Node, bool) {
	i := slices.IndexFunc(nodes, func(n Node) bool { return n.Server })
	if i < 0 {
		return Node{}, false
	}
	return nodes[i], true
}

// Cluster is what an upgrade does to the machines.
type Cluster interface {
	Nodes() ([]Node, error)
	// Apps is how many copies of each app are ready, by namespace/name.
	Apps() (map[string]int, error)
	// Probe starts a pod that uses the cluster's network and names.
	Probe() error
	// SwapServer keeps the server's program and database, and starts r.
	SwapServer(r Release) (apparmor bool, err error)
	RevertServer(from string, database bool) error
	// SwapNode starts r on a machine, which goes back by itself unless
	// KeepNode follows: one that lost the cluster cannot be told to.
	SwapNode(name string, r Release) (apparmor bool, err error)
	KeepNode(name string) error
	// RevertNode returns a machine to the release to, which it had before the
	// last SwapNode. It does nothing to one that runs it already.
	RevertNode(name, to string) error
}

// Upgrader runs an upgrade on a cluster.
type Upgrader struct {
	Cluster Cluster
	Save    func(State)
	// Tries and Wait are how often, and how far apart, health is asked for.
	Tries int
	Wait  time.Duration
}

func (u *Upgrader) step(st *State, format string, args ...any) {
	st.Step = fmt.Sprintf(format, args...)
	if st.Step != "" {
		st.Log = append(st.Log, time.Now().Format("15:04:05 ")+st.Step)
	}
	u.Save(*st)
}

// Upgrade moves the server to r, then every machine that is on, one by one.
// Any failure takes the whole cluster back. st.Skipped and st.Reboot come with
// the machines earlier upgrades left behind, or still to restart.
func (u *Upgrader) Upgrade(st *State, r Release) error {
	nodes, err := u.Cluster.Nodes()
	if err != nil {
		return u.fail(st, err)
	}
	server, ok := Server(nodes)
	if !ok {
		return u.fail(st, errors.New("the cluster has no server"))
	}
	apps, err := u.Cluster.Apps()
	if err != nil {
		return u.fail(st, err)
	}
	st.State, st.From, st.To = Running, server.Version, r.K3s
	due := NeedsReboot(*st, nodes)
	maps.DeleteFunc(st.Reboot, func(name, _ string) bool { return !slices.Contains(due, name) })
	st.RebootBefore = maps.Clone(st.Reboot)
	missed := st.Skipped
	st.Skipped = nil
	for _, n := range nodes {
		if !n.Server && Compare(n.Version, r.K3s) < 0 && (!n.Ready || slices.Contains(missed, n.Name)) {
			st.Skipped = append(st.Skipped, n.Name)
		}
	}

	st.ServerMoved, st.Stranded = true, !SameMinor(st.From, st.To)
	u.step(st, "Updating the server")
	apparmor, err := u.Cluster.SwapServer(r)
	if err == nil {
		err = u.settle(st, server, r.K3s, apparmor)
	}
	if err == nil {
		err = u.healthy(apps)
	}
	if err != nil {
		// The console shows what follows "the server: ", or a machine's name,
		// beside that machine (failureOf in k3s-section.tsx).
		st.FailedOn = server.Name
		return u.TakeBack(st, fmt.Errorf("the server: %w", err))
	}

	for _, n := range nodes {
		if n.Server || !n.Ready || Compare(n.Version, r.K3s) >= 0 {
			continue
		}
		st.Moved = append(st.Moved, n.Name)
		if n.Version != st.From {
			if st.Was == nil {
				st.Was = map[string]string{}
			}
			st.Was[n.Name] = n.Version
		}
		u.step(st, "Updating %s", n.Name)
		if err := u.move(st, n, r, apps); err != nil {
			st.FailedOn = n.Name
			return u.TakeBack(st, fmt.Errorf("%s: %w", n.Name, err))
		}
	}
	caughtUp(st, st.Moved...)
	st.State, st.Stranded = Succeeded, false
	u.step(st, "")
	return nil
}

// move brings one machine to r.
func (u *Upgrader) move(st *State, n Node, r Release, apps map[string]int) error {
	apparmor, err := u.Cluster.SwapNode(n.Name, r)
	if err == nil {
		err = u.settle(st, n, r.K3s, apparmor)
	}
	if err == nil {
		err = u.Cluster.KeepNode(n.Name)
	}
	if err == nil {
		err = u.healthy(apps)
	}
	return err
}

// BeginCatchUp makes st say that one machine moves, and that it goes back to
// the release back when it is cut short.
func BeginCatchUp(st *State, machine, back string) {
	st.CatchUp = &hostagent.K3sCatchUp{Machine: machine, Back: back, State: st.State, Reboot: st.Reboot[machine]}
	st.State = Running
}

// CatchUp brings n, which BeginCatchUp named, to the release the cluster moved
// to. One that fails goes back alone, and stays among those left behind: the
// rest of the cluster has been running on the new release since.
func (u *Upgrader) CatchUp(st *State, n Node, r Release) error {
	u.step(st, "Updating %s, back online", n.Name)
	apps, err := u.Cluster.Apps()
	if err == nil {
		err = u.move(st, n, r, apps)
	}
	if err != nil {
		return u.SendBack(st, err)
	}
	caughtUp(st, n.Name)
	if st.CatchUp.State == Succeeded {
		st.Error, st.FailedOn = "", ""
	}
	u.endCatchUp(st, true)
	return nil
}

// SendBack returns the machine BeginCatchUp named to the release it says. A
// nil cause is a machine meant to go back, any other why it could not follow.
// One that does not go back stays in st.CatchUp, to be tried again.
func (u *Upgrader) SendBack(st *State, cause error) error {
	c := st.CatchUp
	u.step(st, "Going back to %s on %s", c.Back, c.Machine)
	u.awaitServer()
	told := u.Cluster.RevertNode(c.Machine, c.Back)
	err, back := cause, u.ready(c.Machine, c.Back, nil)
	if back != nil {
		err = errors.Join(cause, back, told)
	}
	if c.Reboot != "" {
		st.Reboot[c.Machine] = c.Reboot
	} else {
		delete(st.Reboot, c.Machine)
	}
	if err != nil {
		err = fmt.Errorf("%s stays on %s: %w", c.Machine, c.Back, err)
		st.Error, st.FailedOn = err.Error(), c.Machine
	}
	u.endCatchUp(st, back == nil)
	return err
}

func (u *Upgrader) endCatchUp(st *State, over bool) {
	st.State = st.CatchUp.State
	if over {
		st.CatchUp = nil
	}
	u.step(st, "")
}

// awaitServer waits for k3s to answer, which after a restart takes a while.
func (u *Upgrader) awaitServer() {
	_ = u.until(func() error { _, err := u.Cluster.Nodes(); return err })
}

func caughtUp(st *State, machines ...string) {
	st.Skipped = slices.DeleteFunc(st.Skipped, func(name string) bool { return slices.Contains(machines, name) })
}

// TakeBack returns every machine that moved to the release it had, the server
// last so that none is ever newer than it, and returns cause. Of a catch-up,
// only its own machine moved.
func (u *Upgrader) TakeBack(st *State, cause error) error {
	if st.CatchUp != nil {
		return u.SendBack(st, cause)
	}
	st.Error = cause.Error()
	u.step(st, "Going back to %s", st.From)
	if len(st.Moved) > 0 {
		u.awaitServer()
	}
	var failed []error
	for _, name := range slices.Backward(st.Moved) {
		// A machine that cannot be told to goes back by itself, so what
		// counts is where it ends up.
		was := cmp.Or(st.Was[name], st.From)
		told := u.Cluster.RevertNode(name, was)
		if err := u.ready(name, was, nil); err != nil && !errors.Is(err, errGone) {
			failed = append(failed, fmt.Errorf("%s did not go back: %w", name, errors.Join(err, told)))
		}
	}
	if st.ServerMoved {
		err := u.Cluster.RevertServer(st.From, !SameMinor(st.From, st.To))
		if err == nil {
			err = u.ready("", st.From, nil)
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("the server did not go back: %w", err))
		} else {
			st.Stranded = false
		}
	}
	st.RolledBack, st.Reboot = len(failed) == 0, st.RebootBefore
	return u.fail(st, errors.Join(append([]error{cause}, failed...)...))
}

func (u *Upgrader) fail(st *State, err error) error {
	st.State, st.Error = Failed, err.Error()
	st.RolledBack = st.RolledBack || !st.ServerMoved // nothing to take back
	u.step(st, "")
	return err
}

// settle waits for a machine on its new release, and notes the reboot it needs.
func (u *Upgrader) settle(st *State, was Node, version string, apparmor bool) error {
	var now Node
	if err := u.ready(was.Name, version, &now); err != nil {
		return err
	}
	if apparmor && now.Runtime != was.Runtime {
		if st.Reboot == nil {
			st.Reboot = map[string]string{}
		}
		st.Reboot[was.Name] = now.BootID
	}
	return nil
}

// ready waits for a machine, the server when name is empty, to be ready on
// version.
func (u *Upgrader) ready(name, version string, found *Node) error {
	return u.until(func() error {
		nodes, err := u.Cluster.Nodes()
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n.Name != name && (name != "" || !n.Server) {
				continue
			}
			if !n.Ready || n.Version != version {
				return fmt.Errorf("not ready on %s", version)
			}
			if found != nil {
				*found = n
			}
			return nil
		}
		return errGone
	})
}

// healthy waits for the cluster to run a new pod, and every app as it did.
func (u *Upgrader) healthy(before map[string]int) error {
	if err := u.until(u.Cluster.Probe); err != nil {
		return fmt.Errorf("a test pod did not run: %w", err)
	}
	return u.until(func() error {
		now, err := u.Cluster.Apps()
		if err != nil {
			return err
		}
		var down []string
		for app, ready := range before {
			if have, there := now[app]; there && have < ready {
				down = append(down, app)
			}
		}
		if len(down) > 0 {
			slices.Sort(down)
			return fmt.Errorf("no longer running as before: %s", strings.Join(down, ", "))
		}
		return nil
	})
}

// until asks Tries times, or for as long as Tries waits take: a cluster slow to
// answer must not make it last longer, past nodeSwap's timer.
func (u *Upgrader) until(check func() error) (err error) {
	start := time.Now()
	for i := range u.Tries {
		if i > 0 {
			if time.Since(start) > time.Duration(u.Tries-1)*u.Wait && u.Wait > 0 {
				return err
			}
			time.Sleep(u.Wait)
		}
		if err = check(); err == nil {
			return nil
		}
	}
	return err
}
