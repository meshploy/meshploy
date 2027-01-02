package service

import (
	"context"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/templates"
	"net"
	"testing"
	"time"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/hostagent/dnsprovider"
	"github.com/meshploy/packages/server/config"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
)

// UseHostFolderForTest stands f in for the cluster agent's host folder, as if
// the agent were registered and carried for the API.
func UseHostFolderForTest(s *Services, f hostagent.Folder) {
	s.System.hostFolder = f
	s.Deployments.host = f
	s.TCPRoutes.host = f
}

// UseAgentNodesForTest has the node service follow an edge through an agent
// cluster with no agent set, its host folder f, as an agent API's does.
func UseAgentNodesForTest(s *Services, f hostagent.Folder) {
	a, _ := appk8s.NewAgentCluster()
	s.Nodes.agent = a
	s.Nodes.host = f
	s.Nodes.nodePorts = s.Workloads.nodePortMeshOnly.Store
}

// UseK8sForTest gives the deployment service a cluster client, so tests in
// service_test can drive a deploy against a fake one. Compiled only into tests.
func UseK8sForTest(s *Services, client kubernetes.Interface) {
	s.Deployments.k8s = client
	s.Deployments.cluster = appk8s.NewLocalDriver(client, nil)
}

// RunPipelineForTest builds and rolls out nothing: it stops at the first step
// that needs more than a cluster.
func RunPipelineForTest(ctx context.Context, s *Services, namespace string) {
	s.Deployments.runPipeline(ctx, runPipelineArgs{namespace: namespace, deployment: meshdb.Deployment{}})
}

// UseJobsK8sForTest gives the job service a cluster client, so a test can see
// the schedules it writes there.
func UseJobsK8sForTest(s *Services, client kubernetes.Interface) {
	s.Jobs.k8s = client
}

// UsePullsForTest has previews read list as the open pull requests.
func UsePullsForTest(s *Services, list func(repo string) ([]PullRequest, error)) {
	s.Previews.pulls = func(_ context.Context, _ *meshdb.GitIntegration, repo string) ([]PullRequest, error) {
		return list(repo)
	}
}

// UseChangesForTest has previews read files as what changed between two commits.
func UseChangesForTest(s *Services, files func(from, to string) []string) {
	s.Previews.changes = func(_, from, to string) []string { return files(from, to) }
}

// PullCommentsForTest stands in for the comments GitHub keeps.
type PullCommentsForTest struct {
	Put    func(repo string, number int, id int64, marker, body string) (int64, time.Time, error)
	Remove func(repo string, id int64) error
}

func (c PullCommentsForTest) put(_ context.Context, _ *meshdb.GitIntegration, repo string, number int, id int64, marker, body string) (int64, time.Time, error) {
	return c.Put(repo, number, id, marker, body)
}

func (c PullCommentsForTest) remove(_ context.Context, _ *meshdb.GitIntegration, repo string, _ int, id int64) error {
	return c.Remove(repo, id)
}

// UseCommentsForTest has previews comment through c.
func UseCommentsForTest(s *Services, c PullCommentsForTest) { s.Previews.comments = c }

// CommentForTest is one pass over a project's comments, with any that failed
// due again.
func CommentForTest(s *Services, project uuid.UUID) error {
	s.Previews.commentAfter.Clear()
	return s.Previews.comment(context.Background(), project)
}

var (
	ErrCommentGoneForTest    = errCommentGone
	ErrCommentRefusedForTest = error(commentRefused{})
)

// CommitFromBuildLog exposes the build-log parser to tests.
var CommitFromBuildLog = commitFromBuildLog

// UseWorkloadK8sForTest gives the workload service a cluster client, so a test
// can see what deleting through it removes from the cluster.
func UseWorkloadK8sForTest(s *Services, client kubernetes.Interface) {
	s.Workloads.k8s = client
}

// UseJobK8sForTest gives the job service a cluster client, so a test can
// trigger a run.
func UseJobK8sForTest(s *Services, client kubernetes.Interface) {
	s.Jobs.k8s = client
}

// UseNodeMetricsForTest replaces how the overview reads a node's metrics.
func UseNodeMetricsForTest(s *Services, read func(ctx context.Context, nodeID uuid.UUID) (*NodeMetrics, error)) {
	s.Overview.metrics = read
}

// UseOrphansK8sForTest gives the orphan check a cluster client to compare with.
func UseOrphansK8sForTest(s *Services, client kubernetes.Interface) {
	s.Orphans.k8s = client
}

// UseWorkloadsK8sForTroubleTest is UseWorkloadK8sForTest under the name the
// health tests read best with.
var UseWorkloadsK8sForTroubleTest = UseWorkloadK8sForTest

// RecordStackForTest keeps what a build log says about the app on its
// deployment, as the end of a build does.
func RecordStackForTest(s *Services, deploymentID uuid.UUID, log string) {
	s.Deployments.recordStack(context.Background(), deploymentID, log)
}

// ResolveRegistryForTest is the registry a build config's builds push to.
func ResolveRegistryForTest(s *Services, ctx context.Context, bc *meshdb.BuildConfig) (string, error) {
	host, _, _, err := s.Deployments.resolveRegistry(ctx, bc)
	return host, err
}

// FailDeploymentForTest and SucceedDeploymentForTest end a deployment the way
// a build or rollout does.
func FailDeploymentForTest(s *Services, id uuid.UUID, reason string) {
	s.Deployments.failDeployment(id, reason)
}

func SucceedDeploymentForTest(s *Services, ctx context.Context, id, serviceID uuid.UUID, image string) {
	s.Deployments.succeedDeployment(ctx, id, serviceID, "", image)
}

// PruneImagesForTest keeps a service's images to its limit, as after a build,
// and waits for it.
func PruneImagesForTest(s *Services, ctx context.Context, serviceID uuid.UUID) {
	var bc meshdb.BuildConfig
	if s.Deployments.db.Where("service_id = ?", serviceID).First(&bc).Error == nil {
		s.Deployments.pruneOldImages(ctx, serviceID, bc)
	}
}

// RequestRegistryGCForTest asks for the registry's garbage collection if it
// is due at now, on a gateway whose host agent reports into hostDir.
func RequestRegistryGCForTest(s *Services, ctx context.Context, hostDir string, now time.Time) error {
	s.Deployments.cfg = &config.Config{HostDir: hostDir, BuiltinRegistryEndpoint: "100.64.0.1:5000"}
	defer func() { s.Deployments.cfg = nil }()
	_, err := s.Deployments.requestRegistryGC(ctx, now, false)
	return err
}

// RequestRegistryGCNowForTest asks for it at once, as freeing space does.
func RequestRegistryGCNowForTest(s *Services, ctx context.Context, hostDir string) (bool, error) {
	s.Deployments.cfg = &config.Config{HostDir: hostDir, BuiltinRegistryEndpoint: "100.64.0.1:5000"}
	defer func() { s.Deployments.cfg = nil }()
	return s.Deployments.RequestRegistryGCNow(ctx)
}

// UseNodeK8sForTest gives the node service a cluster client.
func UseNodeK8sForTest(s *Services, client kubernetes.Interface) {
	s.Nodes.k8s = client
	s.Nodes.cluster = appk8s.NewLocalDriver(client, nil)
}

// UsePlacementK8sForTest gives the placement service a cluster client.
func UsePlacementK8sForTest(s *Services, client kubernetes.Interface) {
	s.Placement.k8s = client
}

// PruneAbandonedAppsForTest runs one pass of the abandoned GitHub App reaper
// against cutoff, without waiting for its hour.
func PruneAbandonedAppsForTest(s *Services, cutoff time.Time) {
	s.GitIntegrations.pruneAbandonedApps(context.Background(), cutoff)
}

// AppName exposes the GitHub App name builder to tests.
var AppName = appName

// UseProjectConsolePrefixForTest registers a project console prefix for one
// test, and takes it away again when the test ends.
func UseProjectConsolePrefixForTest(t interface{ Cleanup(func()) }, prefix string) {
	before := projectConsolePrefixes
	RegisterProjectConsolePrefix(prefix)
	t.Cleanup(func() { projectConsolePrefixes = before })
}

// NewIsolationForTest is the isolation service over a given database and
// cluster.
func NewIsolationForTest(gdb *gorm.DB, client kubernetes.Interface) *IsolationService {
	return &IsolationService{db: gdb, k8s: client}
}

// NewDNSProvidersForTest is the DNS provider service with its clients built by
// open, so a test can stand in for the provider.
func NewDNSProvidersForTest(gdb *gorm.DB, open func(kind dnsprovider.Kind, token string) (dnsprovider.Provider, error)) *DNSProviderService {
	return &DNSProviderService{db: gdb, open: open}
}

// NewSandboxForTest is the sandbox service over a given database and cluster.
func NewSandboxForTest(gdb *gorm.DB, client kubernetes.Interface) *SandboxService {
	return &SandboxService{db: gdb, k8s: client}
}

// UseSandboxRuleForTest registers a sandbox rule for one test.
func UseSandboxRuleForTest(t interface{ Cleanup(func()) }, rule SandboxRule) {
	before := sandboxRules
	RegisterSandboxRule(rule)
	t.Cleanup(func() { sandboxRules = before })
}

// UseDNSProvidersForTest makes the services' DNS provider clients come from
// open, and the gateway's public address publicIP.
func UseDNSProvidersForTest(svc *Services, open func(kind dnsprovider.Kind, token string) (dnsprovider.Provider, error), publicIP string) {
	svc.DNSProviders.open = open
	svc.Domains.publicIP = publicIP
}

// UseDNSForTest answers custom hostname verification's lookups from maps, so
// a test needs no records in real DNS. Returns a func that puts DNS back.
func UseDNSForTest(cnames map[string]string, txts map[string][]string) func() {
	oldCNAME, oldTXT := lookupCNAME, lookupTXT
	lookupCNAME = func(host string) (string, error) {
		if c, ok := cnames[host]; ok {
			return c, nil
		}
		return host + ".", nil
	}
	lookupTXT = func(name string) ([]string, error) { return txts[name], nil }
	return func() { lookupCNAME, lookupTXT = oldCNAME, oldTXT }
}

// ServiceEnvForTest exposes what a service's containers are given.
func ServiceEnvForTest(ctx context.Context, s *Services, svc *meshdb.Service) map[string]string {
	out := map[string]string{}
	for _, e := range s.Deployments.serviceEnv(ctx, svc, 3000, uuid.Nil) {
		out[e.Name] = e.Value
	}
	return out
}

// UseEdgeForTest gives the gateway the public address publicIP and has the
// edge name resolve to addrs, forgetting any earlier lookup; the returned
// function puts the resolver back.
func UseEdgeForTest(svc *Services, publicIP string, addrs map[string][]string) func() {
	svc.Domains.publicIP = publicIP
	old := lookupEdge
	lookupEdge = func(_ context.Context, name string) ([]string, error) {
		if a, ok := addrs[name]; ok {
			return a, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	edgeChecked.Lock()
	edgeChecked.name = ""
	edgeChecked.Unlock()
	return func() { lookupEdge = old }
}

// UseClusterAgentForTest puts the services in the mode where the cluster is
// reached only through a cluster agent, as config ClusterAgent does.
func UseClusterAgentForTest(s *Services) *appk8s.AgentCluster {
	a, err := appk8s.NewAgentCluster()
	if err != nil {
		panic(err)
	}
	s.Agent, s.Cluster = a, a
	s.Nodes.agent = a
	return a
}

// RunnerAPI and RunnerSession are what the runner service needs from GitHub,
// for fakes.
type (
	RunnerAPI     = runnerAPI
	RunnerSession = runnerSession
)

// UseRunnerAPIForTest has the runner service talk to api instead of GitHub
// and start runners in cs, and keeps its controller from starting listeners
// of its own: the test runs sessions with RunRunnerSessionForTest.
func UseRunnerAPIForTest(s *Services, api func(*meshdb.RunnerPool, *meshdb.GitIntegration) RunnerAPI, cs kubernetes.Interface) {
	s.Runners.held.Store(true)
	s.Runners.api = api
	s.Runners.k8s = cs
}

// RunRunnerSessionForTest runs one session of a pool's listener until its
// session fails or ctx ends, and returns the pool's view while it was open.
func RunRunnerSessionForTest(ctx context.Context, s *Services, poolID uuid.UUID) error {
	return s.Runners.session(ctx, poolID, &poolListener{})
}

// StartRunnerListenerForTest starts a pool's listener as the controller
// would, even while the controller is held.
func StartRunnerListenerForTest(s *Services, p meshdb.RunnerPool) {
	s.Runners.startListener(context.Background(), p)
}

// PruneRunnerJobsForTest runs the daily clean-up of job history now.
func PruneRunnerJobsForTest(ctx context.Context, s *Services) { s.Runners.pruneJobs(ctx) }

// UseProjectQuotaCheckersForTest stands cs in for the registered project
// quota checkers until the returned function runs.
func UseProjectQuotaCheckersForTest(cs ...ProjectQuotaChecker) (restore func()) {
	prev := projectQuotaCheckers
	projectQuotaCheckers = cs
	return func() { projectQuotaCheckers = prev }
}

// UseDatabaseShellForTest has scripts meant for a database's container run by
// run instead.
func UseDatabaseShellForTest(s *Services, run func(script string) error) {
	s.Deployments.execInDatabase = func(_ context.Context, _, _, script string) error { return run(script) }
}

// ModelsForTest stands in for the cluster's side of a model's download.
type ModelsForTest struct {
	Hub string // the address read in place of Hugging Face
	Log func(namespace, job string) string
}

// UseModelsForTest gives the model service a cluster client and m.
func UseModelsForTest(s *Services, client kubernetes.Interface, m ModelsForTest) {
	s.Models.k8s = client
	s.Models.placement.k8s = client
	s.Models.sandbox.k8s = client
	s.Models.hub = newModelHub(m.Hub)
	s.Models.readLog = func(_ context.Context, namespace, job string) string { return m.Log(namespace, job) }
}

// UseModelAnswersForTest has ask answer in place of a running model.
func UseModelAnswersForTest(s *Services, ask func(app string, body []byte) (string, error)) {
	s.Models.ask = func(_ context.Context, _, app string, body []byte) (string, error) { return ask(app, body) }
}

// TellCallersForTest does what follows a change of a model's key once.
func TellCallersForTest(s *Services) { s.Models.tellCallers(context.Background()) }

// TidyModelsForTest removes idle copies as if it were now.
func TidyModelsForTest(s *Services, now time.Time) error {
	return s.Models.tidy(context.Background(), now)
}

// ReconcileModelsForTest follows the downloads under way once.
func ReconcileModelsForTest(s *Services) { s.Models.reconcile(context.Background()) }

// A waiting deploy looks often in tests. Set before any runs: one test's
// deploys may outlive it.
func init() { modelPoll = 5 * time.Millisecond }

// UseCatalogForTest gives the service hints a template catalog.
func UseCatalogForTest(s *Services, c templates.Catalog) { s.Workloads.catalog = c }

// HoldForTest has runners and models see run as the last upgrade of k3s.
func HoldForTest(s *Services, run hostagent.K3sRun) {
	hold := &K3sHold{host: hostagent.Local("/nonexistent"), run: &run, readAt: time.Now().Add(time.Hour)}
	s.Runners.k3s, s.Models.k3s = hold, hold
}

// BackupWorkForTest is everything that reads or writes a database's data, each
// on something that does not exist: only what surrounds it runs.
func BackupWorkForTest(s *Services) map[string]func(context.Context) {
	return map[string]func(context.Context){
		"backup":         func(ctx context.Context) { s.Backups.execBackup(ctx, uuid.New()) },
		"system backup":  func(ctx context.Context) { s.Backups.execSystemBackup(ctx, uuid.New()) },
		"system restore": func(ctx context.Context) { _ = s.Backups.execSystemRestore(ctx, uuid.New(), "k") },
		"restore": func(ctx context.Context) {
			_ = s.Backups.restoreObject(ctx, meshdb.StorageIntegration{}, "k", meshdb.Service{})
		},
		"restore check": func(ctx context.Context) { s.Backups.runRestoreCheck(ctx, &meshdb.RestoreCheck{}) },
	}
}

// BackupTickForTest is one look of the scheduler at what is due.
func BackupTickForTest(ctx context.Context, s *Services) { s.Backups.schedulerTick(ctx) }

// FollowK3sForTest follows the upgrades of k3s, looking that often.
func FollowK3sForTest(ctx context.Context, s *Services, every time.Duration) {
	go s.System.followK3s(ctx, every)
}

// BackupBeatForTest has a backup under way told again every so often.
func BackupBeatForTest(t *testing.T, every time.Duration) {
	orig := k3sBackupBeat
	t.Cleanup(func() { k3sBackupBeat = orig })
	k3sBackupBeat = every
}

// UsePoolRegistryForTest makes svcs a pool's, with its built-in registry at
// endpoint.
func UsePoolRegistryForTest(svcs *Services, client kubernetes.Interface, endpoint string) {
	r, err := newPoolRegistry(svcs.Deployments.db, endpoint, 4000, "a secret")
	if err != nil {
		panic(err)
	}
	svcs.Deployments.registry = r
	svcs.RegistryGuard = r.guard
	appk8s.CheckImagesIn(client, r.checkImage)
}
