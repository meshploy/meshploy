package dokploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meshploy/apps/cli/internal/migrate/journal"
)

// fakeMoveAPI is Meshploy during a move, recording the order things happened
// in: the order is the safety property, not the individual calls.
type fakeMoveAPI struct {
	started       []string
	stopped       []string
	published     []string
	paused        []string
	tcpPublished  []string
	tcpPaused     []string
	applied       []string
	stackServices map[string][]string
	status        map[string]string
	fail          map[string]error
}

func newMoveAPI() *fakeMoveAPI {
	return &fakeMoveAPI{status: map[string]string{}, fail: map[string]error{},
		stackServices: map[string][]string{}}
}

func (f *fakeMoveAPI) StartService(projectID, serviceID string) error {
	if err := f.fail["start:"+serviceID]; err != nil {
		return err
	}
	f.started = append(f.started, serviceID)
	if _, set := f.status[serviceID]; !set {
		f.status[serviceID] = "running"
	}
	return nil
}

func (f *fakeMoveAPI) StopService(projectID, serviceID string) error {
	if err := f.fail["stop:"+serviceID]; err != nil {
		return err
	}
	f.stopped = append(f.stopped, serviceID)
	return nil
}

func (f *fakeMoveAPI) ServiceStatus(projectID, serviceID string) (string, error) {
	if s, ok := f.status[serviceID]; ok {
		return s, nil
	}
	return "stopped", nil
}

func (f *fakeMoveAPI) PublishRoute(projectID, routeID string) error {
	if err := f.fail["publish:"+routeID]; err != nil {
		return err
	}
	f.published = append(f.published, routeID)
	return nil
}

func (f *fakeMoveAPI) PauseRoute(projectID, routeID string) error {
	f.paused = append(f.paused, routeID)
	return nil
}

func (f *fakeMoveAPI) ApplyStack(projectID, stackID string) error {
	if err := f.fail["apply:"+stackID]; err != nil {
		return err
	}
	f.applied = append(f.applied, stackID)
	return nil
}

// StackServices are what the stack created, once it has been applied.
func (f *fakeMoveAPI) StackServices(projectID, stackID string) ([]string, error) {
	for _, id := range f.applied {
		if id == stackID {
			return f.stackServices[stackID], nil
		}
	}
	return nil, nil
}

func (f *fakeMoveAPI) PublishTCPRoute(projectID, routeID string) error {
	if err := f.fail["publish-tcp:"+routeID]; err != nil {
		return err
	}
	f.tcpPublished = append(f.tcpPublished, routeID)
	return nil
}

func (f *fakeMoveAPI) PauseTCPRoute(projectID, routeID string) error {
	f.tcpPaused = append(f.tcpPaused, routeID)
	return nil
}

type fakeProbe struct {
	err  error
	seen []string
}

func (p *fakeProbe) Probe(host string) error {
	p.seen = append(p.seen, host)
	return p.err
}

// movable builds a prepared, stateless group: one app, one domain, stage 1
// already run so the journal knows what it created.
func movable(t *testing.T) (MoveDeps, *fakeMoveAPI, *fakeRunner, string) {
	t.Helper()
	plan, src := smallPlan(t)

	dir := t.TempDir()
	j, err := journal.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })

	api := newFakeAPI()
	if _, err := Prepare(PrepareDeps{Plan: plan, Source: src, API: api, Journal: j}); err != nil {
		t.Fatal(err)
	}

	// The app's group, without the database, so it is stateless.
	group := Group{ID: "g-web", Name: "web", CanMove: true,
		Members: []GroupMember{{Kind: "application", ID: "a1", Name: "web", Project: "Acme · production"}}}

	dynamic := t.TempDir()
	if err := os.WriteFile(filepath.Join(dynamic, "web-abc.yml"), []byte(appDynamicFile), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{replies: map[string]string{
		"docker service inspect web-abc --format {{.Spec.Mode.Replicated.Replicas}}": "1\n",
		// The compose app the tests add has run on this server.
		"docker ps -aq --filter label=com.docker.compose.project=analytics-abc":                 "cw\n",
		"docker ps --format {{.Names}} --filter label=com.docker.compose.project=analytics-abc": "analytics-abc-web-1\n",
	}}
	moveAPI := newMoveAPI()

	return MoveDeps{
		Plan:    plan,
		Group:   group,
		API:     moveAPI,
		Edge:    EdgeSwitcher{DynamicDir: dynamic, Target: "http://172.17.0.1:8081", Journal: j},
		Control: Control{Runner: runner, Journal: j},
		Probe:   &fakeProbe{},
		Journal: j,
		Sleep:   func(time.Duration) {},
	}, moveAPI, runner, dynamic
}

// The order is the safety property: Dokploy's copy stops before Meshploy's
// starts, so the same application never runs twice against the same data, and
// the domain switches only once the new copy is healthy.
func TestMoveStopsDokployBeforeStartingMeshploy(t *testing.T) {
	d, api, runner, dynamic := movable(t)

	out, err := Move(d)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if !out.Moved || out.Downtime == "" {
		t.Fatalf("result = %+v", out)
	}

	if !runner.didRun("docker service scale --detach web-abc=0") {
		t.Errorf("Dokploy's copy was not stopped: %v", runner.ran)
	}
	if len(api.started) != 1 {
		t.Fatalf("started = %v", api.started)
	}
	// The domain moved, and its route was published only after that.
	switched, _ := os.ReadFile(filepath.Join(dynamic, "web-abc.yml"))
	if !strings.Contains(string(switched), "http://172.17.0.1:8081") {
		t.Errorf("the domain was not switched:\n%s", switched)
	}
	if len(api.published) != 1 {
		t.Errorf("published = %v", api.published)
	}
	if probe := d.Probe.(*fakeProbe); len(probe.seen) != 1 || probe.seen[0] != "web.example.com" {
		t.Errorf("probed %v", probe.seen)
	}
}

// A half-moved group never serves: a failure puts everything back.
func TestAFailedMoveUndoesItself(t *testing.T) {
	d, api, runner, dynamic := movable(t)
	// The copy starts but never becomes healthy.
	api.status["svc-2"] = "stopped"
	api.status["svc-3"] = "stopped"
	d.HealthTimeout = 10 * time.Millisecond

	out, err := Move(d)
	if err == nil {
		t.Fatal("expected the move to fail")
	}
	if out.Moved {
		t.Error("a failed move must not report as moved")
	}
	if !out.UndoneAfterFailure {
		t.Errorf("the group should have put itself back: %+v", out)
	}

	// Dokploy is serving again, Meshploy's copy is stopped, and the domain was
	// never switched.
	if !runner.didRun("docker service scale --detach web-abc=1") {
		t.Errorf("Dokploy's copy was not started again: %v", runner.ran)
	}
	if len(api.stopped) == 0 {
		t.Error("Meshploy's copy was left running")
	}
	if len(api.published) != 0 {
		t.Errorf("a route was published during a failed move: %v", api.published)
	}
	after, _ := os.ReadFile(filepath.Join(dynamic, "web-abc.yml"))
	if string(after) != appDynamicFile {
		t.Errorf("the edge was left switched:\n%s", after)
	}
}

// A domain that does not answer after the move is a failure, not a success with
// a warning - and the group goes back.
func TestADomainThatDoesNotAnswerFailsTheMove(t *testing.T) {
	d, api, runner, dynamic := movable(t)
	d.Probe = &fakeProbe{err: fmt.Errorf("502 from the edge")}

	out, err := Move(d)
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v", err)
	}
	if !out.UndoneAfterFailure {
		t.Errorf("result = %+v", out)
	}
	if len(api.paused) != 1 {
		t.Errorf("the route should have been paused again: %v", api.paused)
	}
	if !runner.didRun("docker service scale --detach web-abc=1") {
		t.Error("Dokploy's copy should be serving again")
	}
	after, _ := os.ReadFile(filepath.Join(dynamic, "web-abc.yml"))
	if string(after) != appDynamicFile {
		t.Error("the domain should have been given back")
	}
}

// A group carrying data is refused when the move has no way to copy it, rather
// than moving the application away from its database.
func TestAGroupWithDataIsRefusedWithoutAWayToCopyIt(t *testing.T) {
	d, _, _, _ := movable(t)
	d.Group.Data = []GroupData{{Name: "db", MB: 120, Move: "dump"}}

	if _, err := Move(d); err == nil || !strings.Contains(err.Error(), "no way to copy it") {
		t.Fatalf("err = %v", err)
	}
}

// A group whose decisions are not made cannot move, and says which.
func TestAGroupThatCannotMoveIsRefusedWithItsBlockers(t *testing.T) {
	d, _, _, _ := movable(t)
	d.Group.CanMove = false
	d.Group.Blockers = []string{"the certificate question is unanswered"}

	_, err := Move(d)
	if err == nil || !strings.Contains(err.Error(), "certificate question") {
		t.Fatalf("err = %v", err)
	}
}

// Without stage 1 there is nothing to start, and the move says so rather than
// stopping Dokploy and leaving the server down.
func TestMovingWithoutPrepareFails(t *testing.T) {
	plan, _ := smallPlan(t)
	j, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()

	api := newMoveAPI()
	d := MoveDeps{
		Plan:    plan,
		Group:   Group{ID: "g", Name: "web", CanMove: true, Members: []GroupMember{{ID: "a1", Name: "web"}}},
		API:     api,
		Control: Control{Runner: &fakeRunner{replies: map[string]string{"docker service inspect web-abc --format {{.Spec.Mode.Replicated.Replicas}}": "1\n"}}, Journal: j},
		Journal: j,
		Sleep:   func(time.Duration) {},
	}
	_, err = Move(d)
	if err == nil || !strings.Contains(err.Error(), "run prepare first") {
		t.Fatalf("err = %v", err)
	}
}

// Re-running a move that already succeeded does not stop Dokploy a second time
// or start a second copy.
func TestMoveIsResumable(t *testing.T) {
	d, api, runner, _ := movable(t)
	if _, err := Move(d); err != nil {
		t.Fatal(err)
	}
	ranBefore, startedBefore := len(runner.ran), len(api.started)

	if _, err := Move(d); err != nil {
		t.Fatal(err)
	}
	if len(api.started) != startedBefore {
		t.Errorf("started again: %v", api.started)
	}
	if len(runner.ran) != ranBefore {
		t.Errorf("touched Docker again: %v", runner.ran[ranBefore:])
	}
}

// A group carrying data moves in one order and only that order: the
// application stops before anything is read, the database is dumped while it
// is still running, it stops only then, and Meshploy's database is running
// before the application that reads it comes up.
func TestAStatefulGroupMovesInTheOnlySafeOrder(t *testing.T) {
	d, _, runner, _ := movable(t)
	mover, _, stream, kube, _ := statefulGroup(t)

	// One group holding both: the application of the move fixture, and the
	// database of the data fixture.
	d.Group = Group{ID: "g-shop", Name: "shop", CanMove: true,
		Members: []GroupMember{
			{Kind: "application", ID: "a1", Name: "web", Project: "Acme · production"},
			{Kind: "database", ID: "d1", Name: "db", Project: "Acme · production"},
		},
		Data: []GroupData{{Name: "db", MB: 120, Move: "dump and restore"}}}

	// The mover works against the move's own journal and ids, as the command
	// wires it.
	mover.Journal, mover.Dir = d.Journal, d.Journal.Dir()
	mover.Plan = d.Plan
	for i := range mover.Plan.Items {
		if mover.Plan.Items[i].ID == "d1" {
			mover.Plan.Items[i].Details["data_mb"] = "120"
			mover.Plan.Items[i].Details["data_move"] = "dump and restore"
		}
	}
	d.Data = &mover
	runner.replies["docker service inspect db-xyz --format {{.Spec.Mode.Replicated.Replicas}}"] = "1\n"

	if _, err := Move(d); err != nil {
		t.Fatalf("%v", err)
	}

	// The journal is one ordered record of everything that happened, across
	// Docker, the data step and Meshploy - so it is what the order is asserted
	// on, rather than three fakes that cannot be compared with each other.
	var steps []string
	for _, e := range mustRead(t, d.Journal) {
		if e.Group == "g-shop" && e.Result == journal.OK {
			steps = append(steps, strings.TrimPrefix(e.Step, "move/g-shop/"))
		}
	}
	want := []string{"stop/a1", "dump/d1", "stop/d1", "start/d1", "data/d1", "start/a1"}
	if got := strings.Join(steps, " "); !strings.HasPrefix(got, strings.Join(want, " ")) {
		t.Fatalf("the group moved in the wrong order:\n got %s\nwant %s first", got, strings.Join(want, " "))
	}
	if !stream.didRun("pg_dump") || !kube.didRun("pg_restore") {
		t.Errorf("the data did not move: %v / %v", stream.ran, kube.ran)
	}
	if !runner.didRun("docker service scale --detach db-xyz=0") {
		t.Errorf("Dokploy's database was not stopped: %v", runner.ran)
	}
}

// The port a database was published on opens when its group moves, and closes
// again if the group goes back: until then Dokploy still holds that port.
func TestMovingAGroupOpensItsPublishedDatabasePort(t *testing.T) {
	d, api, runner, _ := movable(t)
	// Stage 1 created a TCP route for the database, as it does for one Dokploy
	// published.
	if err := d.Journal.Append(journal.Entry{Step: "prepare/tcp/d1", Action: "create-tcp-route",
		Target: "db on :5433", Result: journal.OK, Created: "tcp-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-db", Name: "db", CanMove: true,
		Members: []GroupMember{{Kind: "database", ID: "d1", Name: "db", Project: "Acme · production"}}}
	runner.replies["docker service inspect db-xyz --format {{.Spec.Mode.Replicated.Replicas}}"] = "1\n"

	if _, err := Move(d); err != nil {
		t.Fatal(err)
	}
	if len(api.tcpPublished) != 1 || api.tcpPublished[0] != "tcp-1" {
		t.Fatalf("published = %v", api.tcpPublished)
	}

	// And a rollback closes it.
	entries, _ := journal.Read(d.Journal.Dir())
	res := Rollback{Runner: runner, Meshploy: moveRollback{api}, Journal: d.Journal}.
		Replay(journal.Undoable(entries, "g-db"))
	if len(res.Failures) != 0 {
		t.Fatalf("failures: %v", res.Failures)
	}
	if len(api.tcpPaused) != 1 || api.tcpPaused[0] != "tcp-1" {
		t.Errorf("paused = %v", api.tcpPaused)
	}
}

// A compose app moves as a stack: applied rather than started, and what it
// creates is what a rollback stops. Stopping Dokploy's copy means the whole
// project - its containers are named for their services, so stopping the one
// named after the project stops nothing at all.
func TestMovingAComposeAppAppliesItsStack(t *testing.T) {
	d, api, runner, _ := movable(t)
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "analytics",
		Project: "Acme · production", Verdict: Moves, Details: map[string]string{"app_name": "analytics-abc"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	api.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	api.status["svc-web"], api.status["svc-worker"] = "running", "running"
	runner.replies["docker ps --format {{.Names}} --filter label=com.docker.compose.project=analytics-abc"] =
		"analytics-abc-web-1\nanalytics-abc-worker-1\n"

	if _, err := Move(d); err != nil {
		t.Fatalf("%v", err)
	}
	if !runner.didRun("docker stop analytics-abc-web-1") || !runner.didRun("docker stop analytics-abc-worker-1") {
		t.Errorf("every container of the project should have stopped: %v", runner.ran)
	}
	if len(api.applied) != 1 || api.applied[0] != "stack-1" {
		t.Fatalf("applied = %v", api.applied)
	}

	// Putting it back stops what the stack created, and starts the project again.
	entries, _ := journal.Read(d.Journal.Dir())
	res := Rollback{Runner: runner, Meshploy: moveRollback{api}, Journal: d.Journal}.
		Replay(journal.Undoable(entries, "g-an"))
	if len(res.Failures) != 0 {
		t.Fatalf("failures: %v", res.Failures)
	}
	if len(api.stopped) != 2 {
		t.Errorf("both of the stack's services should have stopped: %v", api.stopped)
	}
	if !runner.didRun("docker start analytics-abc-web-1") {
		t.Errorf("the project should be running again: %v", runner.ran)
	}
}

// A compose app that was moved, put back, and moved again.
//
// Found on a real server: the apply was journalled without an undo, so a
// rollback left it recorded as done while the services it had started were
// stopped by their own undos. The second attempt then skipped straight to
// waiting, and sat there for three minutes while the stack's deployment stayed
// at zero replicas. Applying a stack reconciles its shape, not its power state,
// so the services have to be started explicitly and that start has to happen
// again on a second attempt.
func TestMovingAComposeAppAgainStartsItsServices(t *testing.T) {
	d, api, runner, _ := movable(t)
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "analytics",
		Project: "Acme · production", Verdict: Moves, Details: map[string]string{"app_name": "analytics-abc"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	api.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	api.status["svc-web"], api.status["svc-worker"] = "running", "running"
	runner.replies["docker ps --format {{.Names}} --filter label=com.docker.compose.project=analytics-abc"] =
		"analytics-abc-web-1\nanalytics-abc-worker-1\n"

	if _, err := Move(d); err != nil {
		t.Fatalf("first move: %v", err)
	}
	if len(api.started) != 2 {
		t.Fatalf("the stack's services should have been started, not just applied: %v", api.started)
	}

	entries, _ := journal.Read(d.Journal.Dir())
	res := Rollback{Runner: runner, Meshploy: moveRollback{api}, Journal: d.Journal}.
		Replay(journal.Undoable(entries, "g-an"))
	if len(res.Failures) != 0 {
		t.Fatalf("rollback failures: %v", res.Failures)
	}

	api.started = nil
	if _, err := Move(d); err != nil {
		t.Fatalf("second move: %v", err)
	}
	if len(api.started) != 2 {
		t.Fatalf("a second move must start the stack's services again, which the rollback stopped: %v", api.started)
	}
	// The stack itself is applied once: it was never undone, and re-applying
	// would be work for nothing.
	if len(api.applied) != 1 {
		t.Errorf("applied = %v, the stack should not be applied twice", api.applied)
	}
}

// carryAPI is the move API that can also start a stack on given images.
type carryAPI struct {
	*fakeMoveAPI
	recordsOnly []string
	images      map[string]string
}

func (c *carryAPI) ApplyStackRecords(projectID, stackID string) error {
	c.recordsOnly = append(c.recordsOnly, stackID)
	c.fakeMoveAPI.applied = append(c.fakeMoveAPI.applied, stackID) // what StackServices reads
	return nil
}

func (c *carryAPI) StackServiceRefs(projectID, stackID string) ([]StackServiceRef, error) {
	return []StackServiceRef{{ID: "svc-web", Name: "web"}, {ID: "svc-worker", Name: "worker", Image: "redis:7"}}, nil
}

func (c *carryAPI) SetServiceImage(projectID, serviceID, image string) error {
	c.images[serviceID] = image
	return nil
}

// A compose app's services start on the images their containers run, not on
// a build: one built on the host is pushed to the built-in registry under a tag
// from its ID, one from a registry is pinned by its digest, and the stack is
// applied without rolling anything out.
func TestAComposeAppMovesOnTheImagesItRan(t *testing.T) {
	d, base, runner, _ := movable(t)
	api := &carryAPI{fakeMoveAPI: base, images: map[string]string{}}
	d.API = api
	d.Images = &ImageMover{Runner: runner, Registry: Registry{Endpoint: "100.64.0.1:5000"}, Journal: d.Journal}
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "analytics",
		Project: "Acme · production", Verdict: Moves, Details: map[string]string{"app_name": "analytics-abc"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	base.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	base.status["svc-web"], base.status["svc-worker"] = "running", "running"
	ps := "docker ps -a --filter label=com.docker.compose.project=analytics-abc --filter label=com.docker.compose.service="
	runner.replies[ps+"web --format {{.ID}}"] = "cw\n"
	runner.replies[ps+"worker --format {{.ID}}"] = "ck\n"
	runner.replies["docker inspect cw --format {{.Image}}|{{.Config.Image}}"] = "sha256:aaaaaaaaaaaaaaaaffff|analytics-abc-web\n"
	runner.replies["docker inspect ck --format {{.Image}}|{{.Config.Image}}"] = "sha256:bbbb|redis:7\n"
	runner.replies["docker image inspect sha256:bbbb --format {{range .RepoDigests}}{{.}} {{end}}"] = "redis@sha256:1234 \n"
	runner.replies["docker manifest inspect redis@sha256:1234"] = "{}"

	if _, err := Move(d); err != nil {
		t.Fatalf("%v", err)
	}
	if len(api.recordsOnly) != 1 {
		t.Fatalf("the stack should be applied without a rollout: %v", api.recordsOnly)
	}
	pushed := "100.64.0.1:5000/analytics-abc-web:dokploy-aaaaaaaaaaaa"
	if api.images["svc-web"] != pushed || !runner.didRun("docker push "+pushed) {
		t.Errorf("web: %q, ran %v", api.images["svc-web"], runner.ran)
	}
	if api.images["svc-worker"] != "redis@sha256:1234" {
		t.Errorf("worker should be pinned by digest: %q", api.images["svc-worker"])
	}
	if len(base.started) != 2 {
		t.Errorf("both services should start: %v", base.started)
	}
}

// routingCarryAPI can also make routes: a compose app's are made at move, once
// its stack has the services they point at.
type routingCarryAPI struct {
	*carryAPI
	routes  []RouteSpec
	targets []RouteSpec
}

func (r *routingCarryAPI) CreateRoute(projectID string, spec RouteSpec) (string, error) {
	r.routes = append(r.routes, spec)
	return fmt.Sprintf("route-%d", len(r.routes)), nil
}

func (r *routingCarryAPI) AddRouteTarget(projectID, routeID string, spec RouteSpec) (string, error) {
	r.targets = append(r.targets, spec)
	return routeID, nil
}

// A compose app's domains route to the stack's services by name, one route per
// hostname with a target per path, published once.
func TestAComposeAppsDomainsRouteToItsServices(t *testing.T) {
	d, base, runner, _ := movable(t)
	api := &routingCarryAPI{carryAPI: &carryAPI{fakeMoveAPI: base, images: map[string]string{}}}
	d.API = api
	d.Images = &ImageMover{Runner: runner, Registry: Registry{Endpoint: "100.64.0.1:5000"}, Journal: d.Journal}
	d.Plan.Items = append(d.Plan.Items,
		Item{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production", Verdict: Moves,
			Details: map[string]string{"app_name": "analytics-abc"}},
		Item{Kind: "domain", ID: "cd1", Name: "an.example.com", Verdict: Moves,
			Details: map[string]string{"compose_id": "c1", "service_name": "web", "port": "80"}},
		Item{Kind: "domain", ID: "cd2", Name: "an.example.com/api", Verdict: Moves,
			Details: map[string]string{"compose_id": "c1", "service_name": "worker", "port": "3000", "path": "/api"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Journal.Append(journal.Entry{Step: "cutover/fallback", Result: journal.OK}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	base.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	base.status["svc-web"], base.status["svc-worker"] = "running", "running"
	ps := "docker ps -a --filter label=com.docker.compose.project=analytics-abc --filter label=com.docker.compose.service="
	runner.replies[ps+"web --format {{.ID}}"] = "cw\n"
	runner.replies[ps+"worker --format {{.ID}}"] = "ck\n"
	runner.replies["docker inspect cw --format {{.Image}}|{{.Config.Image}}"] = "sha256:aaaa|nginx:1\n"
	runner.replies["docker inspect ck --format {{.Image}}|{{.Config.Image}}"] = "sha256:bbbb|redis:7\n"
	runner.replies["docker image inspect sha256:aaaa --format {{range .RepoDigests}}{{.}} {{end}}"] = "nginx@sha256:1 \n"
	runner.replies["docker image inspect sha256:bbbb --format {{range .RepoDigests}}{{.}} {{end}}"] = "redis@sha256:2 \n"
	runner.replies["docker manifest inspect nginx@sha256:1"] = "{}"
	runner.replies["docker manifest inspect redis@sha256:2"] = "{}"

	if _, err := Move(d); err != nil {
		t.Fatalf("%v", err)
	}
	if len(api.routes) != 1 || api.routes[0].ServiceID != "svc-web" || api.routes[0].Hostname != "an.example.com" {
		t.Fatalf("routes: %+v", api.routes)
	}
	if len(api.targets) != 1 || api.targets[0].ServiceID != "svc-worker" || api.targets[0].Path != "/api" {
		t.Fatalf("targets: %+v", api.targets)
	}
	if len(base.published) != 1 || base.published[0] != "route-1" {
		t.Errorf("the hostname should be published once: %v", base.published)
	}
}

// tcpCarryAPI can also open a stack service's port on the gateway.
type tcpCarryAPI struct {
	*carryAPI
	tcp []TCPRouteSpec
}

func (a *tcpCarryAPI) CreateServiceTCPRoute(projectID string, spec TCPRouteSpec) (string, error) {
	a.tcp = append(a.tcp, spec)
	return fmt.Sprintf("tcp-%d", spec.GatewayPort), nil
}

// A compose app's port published on every address opens on the gateway at the
// same number once the app is up, and closes again when the group goes back.
func TestAComposeAppKeepsItsPublicPort(t *testing.T) {
	d, base, runner, _ := movable(t)
	api := &tcpCarryAPI{carryAPI: &carryAPI{fakeMoveAPI: base, images: map[string]string{}}}
	d.API = api
	d.Images = &ImageMover{Runner: runner, Registry: Registry{Endpoint: "100.64.0.1:5000"}, Journal: d.Journal}
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production",
		Verdict: Moves, Details: map[string]string{"app_name": "analytics-abc", "public_ports": "worker:5672:5672"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	base.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	base.status["svc-web"], base.status["svc-worker"] = "running", "running"
	ps := "docker ps -a --filter label=com.docker.compose.project=analytics-abc --filter label=com.docker.compose.service="
	runner.replies[ps+"web --format {{.ID}}"] = "cw\n"
	runner.replies[ps+"worker --format {{.ID}}"] = "ck\n"
	runner.replies["docker inspect cw --format {{.Image}}|{{.Config.Image}}"] = "sha256:aaaa|nginx:1\n"
	runner.replies["docker inspect ck --format {{.Image}}|{{.Config.Image}}"] = "sha256:bbbb|rabbitmq:3\n"
	runner.replies["docker image inspect sha256:aaaa --format {{range .RepoDigests}}{{.}} {{end}}"] = "nginx@sha256:1 \n"
	runner.replies["docker image inspect sha256:bbbb --format {{range .RepoDigests}}{{.}} {{end}}"] = "rabbitmq@sha256:2 \n"
	runner.replies["docker manifest inspect nginx@sha256:1"] = "{}"
	runner.replies["docker manifest inspect rabbitmq@sha256:2"] = "{}"

	if _, err := Move(d); err != nil {
		t.Fatalf("%v", err)
	}
	if len(api.tcp) != 1 || api.tcp[0] != (TCPRouteSpec{GatewayPort: 5672, ServiceID: "svc-worker", ServicePort: 5672, Zone: "public"}) {
		t.Fatalf("tcp routes: %+v", api.tcp)
	}
	if len(base.tcpPublished) != 1 || base.tcpPublished[0] != "tcp-5672" {
		t.Errorf("the port should open once the app is up: %v", base.tcpPublished)
	}
}

// A compose app whose move failed after its stack was applied is not moved:
// the stack counts as started only once its services are up, and that is put
// back with the rest.
func TestAFailedComposeMoveIsNotReportedMoved(t *testing.T) {
	d, base, runner, _ := movable(t)
	api := &carryAPI{fakeMoveAPI: base, images: map[string]string{}}
	d.API = api
	d.Images = &ImageMover{Runner: runner, Registry: Registry{Endpoint: "100.64.0.1:5000"}, Journal: d.Journal}
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "analytics",
		Project: "Acme · production", Verdict: Moves, Details: map[string]string{"app_name": "analytics-abc"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	d.Plan.Groups = []Group{d.Group}
	base.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	base.fail["start:svc-worker"] = fmt.Errorf("image pull failed")
	for _, c := range []string{"web", "worker"} {
		runner.replies["docker ps -a --filter label=com.docker.compose.project=analytics-abc --filter label=com.docker.compose.service="+c+" --format {{.ID}}"] = "c" + c + "\n"
		runner.replies["docker inspect c"+c+" --format {{.Image}}|{{.Config.Image}}"] = "sha256:" + c + "|" + c + ":1\n"
		runner.replies["docker image inspect sha256:"+c+" --format {{range .RepoDigests}}{{.}} {{end}}"] = c + "@sha256:1 \n"
		runner.replies["docker manifest inspect "+c+"@sha256:1"] = "{}"
	}

	if _, err := Move(d); err == nil {
		t.Fatal("the move should fail")
	}
	if p := Progress(d.Plan, d.Journal, time.Now()); p.Groups[0].Moved {
		t.Error("a group that put itself back is not moved")
	}
}

// filesCarryAPI takes files with a records-only apply, and limits.
type filesCarryAPI struct {
	*carryAPI
	files  map[string]string
	limits map[string]string
}

func (a *filesCarryAPI) ApplyStackRecordsWithFiles(projectID, stackID string, files map[string]string) error {
	a.files = files
	return a.ApplyStackRecords(projectID, stackID)
}

func (a *filesCarryAPI) SetServiceLimits(projectID, serviceID, cpu, memory string) error {
	a.limits[serviceID] = cpu + " " + memory
	return nil
}

type fakeRepo map[string]map[string]string

func (f fakeRepo) Tree(root string) (map[string]string, error) {
	if t, ok := f[root]; ok {
		return t, nil
	}
	return nil, fmt.Errorf("%s: no such file", root)
}

// A git stack's repository files come from Dokploy's checkout, keyed as the
// compose file names them, and each service keeps the limits its container
// had - the whole machine where Docker set none.
func TestAComposeAppBringsItsFilesAndLimits(t *testing.T) {
	d, base, runner, _ := movable(t)
	api := &filesCarryAPI{carryAPI: &carryAPI{fakeMoveAPI: base, images: map[string]string{}}, limits: map[string]string{}}
	d.API = api
	d.Images = &ImageMover{Runner: runner, Registry: Registry{Endpoint: "100.64.0.1:5000"}, Journal: d.Journal}
	d.Repo = fakeRepo{
		"/etc/dokploy/compose/analytics-abc/code/scripts":      {"migrate.sh": "#!/bin/sh\n", "sql/1.sql": "select 1;"},
		"/etc/dokploy/compose/analytics-abc/code/servers.json": {"": "{}"},
	}
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production",
		Verdict: Moves, Details: map[string]string{"app_name": "analytics-abc", "compose_path": "./docker-compose.yml",
			"repo_files": "./scripts,./servers.json"}})
	if err := d.Journal.Append(journal.Entry{Step: "prepare/stack/c1", Action: "create-stack",
		Target: "analytics", Result: journal.OK, Created: "stack-1"}); err != nil {
		t.Fatal(err)
	}
	d.Group = Group{ID: "g-an", Name: "analytics", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "analytics", Project: "Acme · production"}}}
	base.stackServices["stack-1"] = []string{"svc-web", "svc-worker"}
	base.status["svc-web"], base.status["svc-worker"] = "running", "running"
	for _, c := range []string{"web", "worker"} {
		runner.replies["docker ps -a --filter label=com.docker.compose.project=analytics-abc --filter label=com.docker.compose.service="+c+" --format {{.ID}}"] = "c" + c + "\n"
		runner.replies["docker inspect c"+c+" --format {{.Image}}|{{.Config.Image}}"] = "sha256:" + c + "|" + c + ":1\n"
		runner.replies["docker image inspect sha256:"+c+" --format {{range .RepoDigests}}{{.}} {{end}}"] = c + "@sha256:1 \n"
		runner.replies["docker manifest inspect "+c+"@sha256:1"] = "{}"
	}
	runner.replies["docker inspect cweb --format {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}"] = "0 0\n"
	runner.replies["docker inspect cworker --format {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}"] = "500000000 268435456\n"
	runner.replies["nproc"] = "12\n"
	runner.replies["cat /proc/meminfo"] = "MemTotal:       32749324 kB\nMemFree: 1 kB\n"

	if _, err := Move(d); err != nil {
		t.Fatalf("%v", err)
	}
	want := map[string]string{"scripts/migrate.sh": "#!/bin/sh\n", "scripts/sql/1.sql": "select 1;", "servers.json": "{}"}
	if fmt.Sprint(api.files) != fmt.Sprint(want) {
		t.Errorf("files = %v", api.files)
	}
	if api.limits["svc-web"] != "12000m 31981Mi" || api.limits["svc-worker"] != "500m 268435456" {
		t.Errorf("limits = %v", api.limits)
	}
}

// A compose app that never ran - its build failed - has nothing to move, and
// the move says so before touching anything.
func TestAComposeAppThatNeverRanIsNotMoved(t *testing.T) {
	d, base, runner, _ := movable(t)
	d.API = &carryAPI{fakeMoveAPI: base, images: map[string]string{}}
	d.Images = &ImageMover{Runner: runner, Registry: Registry{Endpoint: "100.64.0.1:5000"}, Journal: d.Journal}
	d.Plan.Items = append(d.Plan.Items, Item{Kind: "compose", ID: "c1", Name: "settrip", Verdict: Moves,
		Details: map[string]string{"app_name": "settrip-abc"}})
	d.Group = Group{ID: "g-st", Name: "settrip", CanMove: true,
		Members: []GroupMember{{Kind: "compose", ID: "c1", Name: "settrip"}}}
	runner.replies["docker ps -aq --filter label=com.docker.compose.project=settrip-abc"] = ""

	_, err := Move(d)
	if err == nil || !strings.Contains(err.Error(), "deploy it there first") {
		t.Fatalf("err = %v", err)
	}
	if len(base.stopped) != 0 || len(base.started) != 0 || len(base.applied) != 0 {
		t.Errorf("nothing should have been touched: stopped %v started %v applied %v", base.stopped, base.started, base.applied)
	}
}

// An application that is not running in Dokploy, or was never deployed there,
// moves without being started, and does not hold the server back.
func TestAStoppedApplicationMovesStopped(t *testing.T) {
	inspect := "docker service inspect web-abc --format {{.Spec.Mode.Replicated.Replicas}}"
	for name, never := range map[string]bool{"stopped": false, "never deployed": true} {
		t.Run(name, func(t *testing.T) {
			d, api, runner, dynamic := movable(t)
			runner.replies[inspect] = "0\n"
			if never {
				for i := range d.Plan.Items {
					if d.Plan.Items[i].ID == "a1" {
						d.Plan.Items[i].Running = nil
					}
				}
				delete(runner.replies, inspect)
				runner.errs = map[string]error{inspect: errors.New("docker: exit status 1: Error: no such service: web-abc")}
				if err := os.Remove(filepath.Join(dynamic, "web-abc.yml")); err != nil {
					t.Fatal(err)
				}
			}
			out, err := Move(d)
			if err != nil || !out.Moved {
				t.Fatalf("%v %+v", err, out)
			}
			if len(api.started) != 0 || len(api.published) != 1 || len(d.Probe.(*fakeProbe).seen) != 0 {
				t.Errorf("started %v, published %v", api.started, api.published)
			}
			for _, g := range Progress(Plan{Groups: []Group{d.Group}}, d.Journal, time.Now()).Groups {
				if !g.Moved {
					t.Errorf("%+v", g)
				}
			}
		})
	}
}
