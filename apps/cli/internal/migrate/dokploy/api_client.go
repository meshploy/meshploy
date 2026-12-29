package dokploy

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/meshploy/packages/client"
)

// The real Meshploy behind the API the migration engine writes to.
//
// Thin on purpose: the engine decides what to create and in what order, and
// this only translates. Anything that needs a decision belongs in the engine,
// where it can be tested without a server.

// ClientAPI implements API against a running Meshploy.
type ClientAPI struct {
	C     *client.Client
	OrgID string
}

// CreateProject returns the id of a project with this name, making one if there
// is none.
//
// Reused rather than duplicated, because stage 1 may be run again after a
// failure and a second "Acme" project would split the server in half. The
// existing one is matched on name, which is what an operator sees.
func (a ClientAPI) CreateProject(name string) (string, error) {
	existing, err := a.C.ListProjects(a.OrgID)
	if err != nil {
		return "", err
	}
	for _, p := range existing {
		if strings.EqualFold(p.Name, name) {
			return p.ID, nil
		}
	}
	p, err := a.C.CreateProject(a.OrgID, name)
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

// CreateService creates a workload, stopped.
//
// Creating does not deploy: a service is born stopped and only a deploy starts
// it, which is exactly what stage 1 wants. Stage 2 starts the ones whose group
// is moving.
func (a ClientAPI) CreateService(projectID string, spec ServiceSpec) (string, error) {
	body := client.CreateServiceBody{
		Name:    spec.Name,
		Image:   spec.Image,
		Type:    spec.Type,
		GitRepo: spec.GitRepo,
		Branch:  spec.Branch,
		EnvVars: spec.EnvVars,

		CPULimit: spec.CPULimit, MemoryLimit: spec.MemoryLimit,
		CPURequest:    requestUnder(spec.CPULimit, defaultCPURequest),
		MemoryRequest: requestUnder(spec.MemoryLimit, defaultMemoryRequest),
		Ports:         servicePorts(spec.Ports),
	}
	if spec.Type == "database" {
		// The credentials the data already uses: a dump restored into a
		// database with a different user or name would not be the same
		// database, and the app's connection string names both.
		body.Engine, body.Version = spec.Engine, spec.Version
		body.DBName, body.DBUser, body.DBPassword = spec.DBName, spec.DBUser, spec.Password
		body.StorageGB = spec.StorageGB
	}
	svc, err := a.C.CreateService(a.OrgID, projectID, body)
	if err != nil {
		return "", err
	}
	return svc.ID, nil
}

// ClusterHostname is the name this workload answers to inside the cluster,
// which is what another workload's environment has to reach it by.
func (a ClientAPI) ClusterHostname(projectID, serviceID string) (string, error) {
	svc, err := a.C.GetService(a.OrgID, projectID, serviceID)
	if err != nil {
		return "", err
	}
	if svc.Type == "database" {
		return a.DatabaseSlug(projectID, serviceID)
	}
	if svc.Slug == "" {
		return "", fmt.Errorf("%s has no cluster name", svc.Name)
	}
	return svc.Slug, nil
}

// servicePorts names the ports a migrated workload listens on. The first is
// primary - it is the one the app's own hostname routes to - and every one is
// public, because each exists precisely because a domain points at it.
func servicePorts(ports []int) []client.ServicePortBody {
	out := make([]client.ServicePortBody, 0, len(ports))
	for i, p := range ports {
		name := "http"
		if i > 0 {
			name = fmt.Sprintf("http-%d", p)
		}
		out = append(out, client.ServicePortBody{
			Name: name, Port: p, IsHTTP: true, IsPrimary: i == 0, IsPublic: true,
		})
	}
	return out
}

func (a ClientAPI) SetEnvVars(projectID, serviceID, env string) error {
	return a.C.SetEnvVars(a.OrgID, projectID, serviceID, env)
}

// CreateRoute creates a route paused: it exists, serves nothing, and gets no
// certificate until its group moves and the console publishes it.
func (a ClientAPI) CreateRoute(projectID string, spec RouteSpec) (string, error) {
	if spec.Hostname == "" {
		return "", fmt.Errorf("a route needs a hostname")
	}
	paused := false
	body := client.CreateRouteBody{
		Hostname:  &spec.Hostname,
		ServiceID: &spec.ServiceID,
		Published: &paused,
		Path:      spec.Path,
		StripPath: spec.StripPath,
	}
	// The container port Dokploy's domain names, which the route keeps to:
	// a service's primary port is not always the one its domain served.
	if spec.Port != 0 {
		port := spec.Port
		body.TargetPort = &port
	}
	r, err := a.C.CreateRoute(a.OrgID, projectID, body)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

// CreateTCPRoute publishes a database's port on the gateway, paused.
//
// Dokploy publishes a database by giving it a host port; Meshploy publishes one
// by giving the gateway a TCP route. Created closed, like every other route
// here, and opened when its group moves.
func (a ClientAPI) CreateTCPRoute(projectID string, spec TCPRouteSpec) (string, error) {
	if spec.GatewayPort == 0 {
		return "", fmt.Errorf("a TCP route needs the port to publish")
	}
	// A database Meshploy keeps to itself cannot be routed to: the gateway
	// forwards to a NodePort, and an in-cluster database has none. Dokploy
	// published this one on a host port, so publishing it here is carrying
	// across a decision the operator already made, not making a new one.
	exposed := true
	if _, err := a.C.UpdateDatabaseConfig(a.OrgID, projectID, spec.ServiceID,
		client.UpdateDatabaseConfigBody{MeshExposed: &exposed}); err != nil {
		return "", fmt.Errorf("give %s mesh access: %w", spec.ServiceID, err)
	}
	return a.CreateServiceTCPRoute(projectID, spec)
}

// CreateServiceTCPRoute publishes a workload's port on the gateway, paused: a
// compose service's port Docker published on every address. The service
// already has the NodePort a stack gives every port it publishes.
func (a ClientAPI) CreateServiceTCPRoute(projectID string, spec TCPRouteSpec) (string, error) {
	if spec.GatewayPort == 0 {
		return "", fmt.Errorf("a TCP route needs the port to publish")
	}
	paused := false
	zone := spec.Zone
	if zone == "" {
		zone = "public"
	}
	body := client.CreateTCPRouteBody{
		GatewayPort: spec.GatewayPort,
		ServiceID:   &spec.ServiceID,
		Zone:        zone,
		Published:   &paused,
	}
	if spec.ServicePort != 0 {
		port := spec.ServicePort
		body.ServicePort = &port
	}
	r, err := a.C.CreateTCPRoute(a.OrgID, projectID, body)
	if err != nil {
		return "", err
	}
	return r.ID, nil
}

func (a ClientAPI) PublishTCPRoute(projectID, routeID string) error {
	_, err := a.C.PublishTCPRoute(a.OrgID, projectID, routeID)
	return err
}

func (a ClientAPI) PauseTCPRoute(projectID, routeID string) error {
	_, err := a.C.PauseTCPRoute(a.OrgID, projectID, routeID)
	return err
}

// CreateRegistry carries a registry connection across, reusing one of the same
// name: a second run of stage 1 must not leave two.
func (a ClientAPI) CreateRegistry(spec RegistrySpec) (string, error) {
	existing, err := a.C.ListRegistryIntegrations(a.OrgID)
	if err != nil {
		return "", err
	}
	for _, r := range existing {
		if strings.EqualFold(r.Name, spec.Name) {
			return r.ID, nil
		}
	}
	reg, err := a.C.CreateRegistryIntegration(a.OrgID, client.CreateRegistryBody{
		Name: spec.Name, Provider: "custom", Endpoint: spec.Endpoint,
		Namespace: spec.Namespace, Username: spec.Username, Password: spec.Password,
	})
	if err != nil {
		return "", err
	}
	return reg.ID, nil
}

// CreateStorage carries an object store across, reusing one of the same name.
func (a ClientAPI) CreateStorage(spec StorageSpec) (string, error) {
	existing, err := a.C.ListStorageIntegrations(a.OrgID)
	if err != nil {
		return "", err
	}
	for _, s := range existing {
		if strings.EqualFold(s.Name, spec.Name) {
			return s.ID, nil
		}
	}
	st, err := a.C.CreateStorageIntegration(a.OrgID, client.CreateStorageBody{
		Name: spec.Name, Provider: spec.Provider, Endpoint: spec.Endpoint, Region: spec.Region,
		Bucket: spec.Bucket, AccessKeyID: spec.AccessKey, SecretAccessKey: spec.SecretKey,
	})
	if err != nil {
		return "", err
	}
	return st.ID, nil
}

// CreateGit carries a git connection whose credentials are the account's rather
// than the server's - which in practice means Bitbucket.
func (a ClientAPI) CreateGit(spec GitSpec) (string, error) {
	existing, err := a.C.ListGitIntegrations(a.OrgID)
	if err != nil {
		return "", err
	}
	for _, g := range existing {
		if strings.EqualFold(g.Name, spec.Name) {
			return g.ID, nil
		}
	}
	g, err := a.C.CreatePATIntegration(a.OrgID, spec.Provider, spec.Name, spec.BaseURL, spec.Groups, spec.Token)
	if err != nil {
		return "", err
	}
	return g.ID, nil
}

// CreateStack creates a compose app, not applied.
//
// Reusing one of the same name in the project, like every other create here: a
// second run of stage 1 must not leave two stacks where the workloads can only
// belong to one.
func (a ClientAPI) CreateStack(projectID string, spec StackSpec) (string, error) {
	existing, err := a.C.ListStacks(a.OrgID, projectID)
	if err != nil {
		return "", err
	}
	for _, st := range existing {
		if strings.EqualFold(st.Name, spec.Name) {
			return st.ID, nil
		}
	}
	body := client.CreateStackBody{Name: spec.Name, Spec: spec.Spec, Variables: spec.Variables}
	if spec.Repo != "" {
		// The file lives in git and goes on living there: "repo" is a stack
		// that reads its compose file from the repository on every deploy.
		body.GitMode, body.GitRepo, body.GitBranch, body.GitPath = "repo", spec.Repo, spec.Branch, spec.Path
	}
	st, err := a.C.CreateStack(a.OrgID, projectID, body)
	if err != nil {
		return "", err
	}
	return st.ID, nil
}

// CreateBackup recreates a database's schedule.
func (a ClientAPI) CreateBackup(projectID string, spec BackupSpec) (string, error) {
	b, err := a.C.CreateBackupConfig(a.OrgID, projectID, spec.ServiceID, client.CreateBackupConfigBody{
		StorageIntegrationID: spec.StorageID,
		Schedule:             spec.Schedule,
		RetentionDays:        spec.Retention,
		PathPrefix:           spec.Prefix,
	})
	if err != nil {
		return "", err
	}
	// A schedule Dokploy had turned off stays off here: it is a decision
	// somebody made, and a migration that quietly starts backing up again is
	// writing to somebody's bucket without being asked.
	if !spec.Enabled {
		off := false
		if _, err := a.C.UpdateBackupConfig(a.OrgID, projectID, spec.ServiceID, b.ID,
			client.UpdateBackupConfigBody{Enabled: &off}); err != nil {
			return b.ID, err
		}
	}
	return b.ID, nil
}

// CreateVolume makes a volume, reusing one of the same name in the project: a
// re-run of stage 1 must not leave two volumes where the data can only go in
// one.
func (a ClientAPI) CreateVolume(projectID, name string, storageGB int) (string, error) {
	existing, err := a.C.ListVolumes(a.OrgID, projectID)
	if err != nil {
		return "", err
	}
	for _, v := range existing {
		if strings.EqualFold(v.Name, name) {
			return v.ID, nil
		}
	}
	v, err := a.C.CreateVolume(a.OrgID, projectID, client.CreateVolumeBody{Name: name, StorageGB: storageGB})
	if err != nil {
		return "", err
	}
	return v.ID, nil
}

func (a ClientAPI) AttachVolume(projectID, volumeID, serviceID, mountPath string) error {
	_, err := a.C.AttachVolume(a.OrgID, projectID, volumeID, client.AttachVolumeBody{
		ServiceID: serviceID, MountPath: mountPath,
	})
	return err
}

func (a ClientAPI) CreateConfigFile(projectID, serviceID, name, path, content string) error {
	f, err := a.C.CreateConfigFile(a.OrgID, projectID, name, path, content)
	if err != nil {
		return err
	}
	return a.C.AttachConfigFile(a.OrgID, projectID, f.ID, serviceID)
}

// BuiltinRegistry is where locally built images are carried to: the registry
// Meshploy runs on the gateway, seeded per organisation at install.
//
// Read from the API rather than from the host's .env, so the migrator uses the
// endpoint Meshploy itself believes in. An install without one returns an empty
// registry, and images are then left as they are.
func (a ClientAPI) BuiltinRegistry() (Registry, error) {
	list, err := a.C.ListRegistryIntegrations(a.OrgID)
	if err != nil {
		return Registry{}, err
	}
	for _, r := range list {
		if r.Provider == "builtin" && r.Endpoint != "" {
			reg := Registry{Endpoint: r.Endpoint}
			// The built-in registry runs on this gateway, where the migration
			// runs too: pushed to through loopback, which Docker allows over
			// plain HTTP, where the mesh address needs an insecure-registries
			// entry the old platform's Docker does not have - and adding one
			// means restarting the Docker everything still runs on.
			if _, port, err := net.SplitHostPort(r.Endpoint); err == nil {
				reg.PushVia = net.JoinHostPort("127.0.0.1", port)
			}
			return reg, nil
		}
	}
	return Registry{}, nil
}

// ── Stage 2 ──────────────────────────────────────────────────────────────────

func (a ClientAPI) StartService(projectID, serviceID string) error {
	return a.C.StartService(a.OrgID, projectID, serviceID)
}

func (a ClientAPI) StopService(projectID, serviceID string) error {
	return a.C.StopService(a.OrgID, projectID, serviceID)
}

// ServiceStatus is what the move waits on, and it means a workload that is
// actually up.
//
// The stored status alone does not: Meshploy records "running" the moment the
// start is accepted, which is before the cluster has scheduled anything. A
// move that trusted it switched the domain, and restored a database, into a
// pod that did not exist yet - so a service is only running here once one of
// its pods is ready.
func (a ClientAPI) ServiceStatus(projectID, serviceID string) (string, error) {
	svc, err := a.C.GetService(a.OrgID, projectID, serviceID)
	if err != nil {
		return "", err
	}
	if svc.Status != "running" {
		return svc.Status, nil
	}
	if _, err := a.RunningPod(projectID, serviceID); err != nil {
		return "starting", nil
	}
	return svc.Status, nil
}

func (a ClientAPI) PublishRoute(projectID, routeID string) error {
	_, err := a.C.PublishRoute(a.OrgID, projectID, routeID)
	return err
}

func (a ClientAPI) PauseRoute(projectID, routeID string) error {
	_, err := a.C.PauseRoute(a.OrgID, projectID, routeID)
	return err
}

// ── Stage 4 ──────────────────────────────────────────────────────────────────

// MigrationAgentName is the principal the migration acts as. It matches what
// the API creates, because finish has to find it by name to take it away.
const MigrationAgentName = "dokploy-migration"

// RevokeMigrationAgent removes the principal this migration has been acting as,
// and with it the token on the host. Last of all, because everything else here
// needs it.
//
// Idempotent: an operator may have removed it themselves, and finishing twice
// must not fail on the second time.
func (a ClientAPI) RevokeMigrationAgent() error {
	agents, err := a.C.ListAgents(a.OrgID)
	if err != nil {
		return err
	}
	for _, agent := range agents {
		if agent.Name == MigrationAgentName {
			return a.C.DeleteAgent(a.OrgID, agent.ID)
		}
	}
	return nil
}

// ApplyStack starts a compose app: a stack is applied, not started.
func (a ClientAPI) ApplyStack(projectID, stackID string) error {
	_, err := a.C.ApplyStack(a.OrgID, projectID, stackID)
	return err
}

// ApplyStackRecords applies a stack's records and rolls nothing out.
func (a ClientAPI) ApplyStackRecords(projectID, stackID string) error {
	_, err := a.C.ApplyStackRecordsOnly(a.OrgID, projectID, stackID)
	return err
}

// ApplyStackRecordsWithFiles is ApplyStackRecords with the files the stack's
// compose file mounts from its repository, read from the old checkout.
func (a ClientAPI) ApplyStackRecordsWithFiles(projectID, stackID string, files map[string]string) error {
	r, err := a.C.ApplyStackRecordsOnly(a.OrgID, projectID, stackID, files)
	if err != nil {
		return err
	}
	// The plan said these files come across. One that did not is a service
	// that starts without its migrations or its settings, so the move stops
	// here, before anything of Dokploy's has.
	var missing []string
	for _, w := range r.Warnings {
		if strings.Contains(w, "bind mount of .") && strings.Contains(w, "left out") {
			missing = append(missing, w)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("repository files did not come across:\n  %s", strings.Join(missing, "\n  "))
	}
	return nil
}

// SetServiceLimits sets a service's CPU and memory limits.
func (a ClientAPI) SetServiceLimits(projectID, serviceID, cpu, memory string) error {
	body := client.UpdateServiceBody{CPULimit: &cpu, MemoryLimit: &memory}
	if r := requestUnder(cpu, defaultCPURequest); r != "" {
		body.CPURequest = &r
	}
	if r := requestUnder(memory, defaultMemoryRequest); r != "" {
		body.MemoryRequest = &r
	}
	_, err := a.C.UpdateService(a.OrgID, projectID, serviceID, body)
	return err
}

// What a service asks for when nothing says: thousandths of a CPU, and bytes.
const (
	defaultCPURequest    = 100
	defaultMemoryRequest = 256 << 20
)

// requestUnder is the request a limit smaller than the default one needs, since
// Kubernetes refuses a workload that asks for more than it may use. Empty where
// the default fits.
func requestUnder(limit string, def int64) string {
	number, unit := limit, int64(1)
	if v, ok := strings.CutSuffix(limit, "Mi"); ok {
		number, unit = v, 1<<20
	} else if v, ok := strings.CutSuffix(limit, "m"); ok {
		number = v
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n <= 0 || n*unit >= def {
		return ""
	}
	return limit
}

// StackServiceRefs are a stack's services with their names and images.
func (a ClientAPI) StackServiceRefs(projectID, stackID string) ([]StackServiceRef, error) {
	services, err := a.C.ListStackServices(a.OrgID, projectID, stackID)
	if err != nil {
		return nil, err
	}
	out := make([]StackServiceRef, 0, len(services))
	for _, s := range services {
		out = append(out, StackServiceRef{ID: s.ID, Name: s.Name, Image: s.Image})
	}
	return out, nil
}

// SetServiceImage sets the image a service runs, without deploying it.
func (a ClientAPI) SetServiceImage(projectID, serviceID, image string) error {
	_, err := a.C.UpdateService(a.OrgID, projectID, serviceID, client.UpdateServiceBody{Image: &image})
	return err
}

// StackServices are the services a stack created.
func (a ClientAPI) StackServices(projectID, stackID string) ([]string, error) {
	services, err := a.C.ListStackServices(a.OrgID, projectID, stackID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(services))
	for _, s := range services {
		out = append(out, s.ID)
	}
	return out, nil
}

// ── Stage 2: data ────────────────────────────────────────────────────────────

// ProjectSlug is the Kubernetes namespace a project's workloads run in.
func (a ClientAPI) ProjectSlug(projectID string) (string, error) {
	projects, err := a.C.ListProjects(a.OrgID)
	if err != nil {
		return "", err
	}
	for _, p := range projects {
		if p.ID == projectID {
			return p.Slug, nil
		}
	}
	return "", fmt.Errorf("project %s is no longer in Meshploy", projectID)
}

// DatabaseSlug is what a managed database's objects are named from, which is
// not the service's own slug: its claim is this name with "-data".
func (a ClientAPI) DatabaseSlug(projectID, serviceID string) (string, error) {
	dc, err := a.C.GetDatabaseConfig(a.OrgID, projectID, serviceID)
	if err != nil {
		return "", err
	}
	if dc.Slug == "" {
		return "", fmt.Errorf("this database has no cluster name yet")
	}
	return dc.Slug, nil
}

// VolumeSlug is the claim a volume's data lives in.
func (a ClientAPI) VolumeSlug(projectID, volumeID string) (string, error) {
	v, err := a.C.GetVolume(a.OrgID, projectID, volumeID)
	if err != nil {
		return "", err
	}
	if v.Slug == "" {
		return "", fmt.Errorf("volume %s has no claim yet", v.Name)
	}
	return v.Slug, nil
}

// StackVolumeClaim is the claim of the project's volume of this name, which a
// stack's apply made for a compose named volume.
func (a ClientAPI) StackVolumeClaim(projectID, name string) (string, error) {
	vols, err := a.C.ListVolumes(a.OrgID, projectID)
	if err != nil {
		return "", err
	}
	for _, v := range vols {
		if v.Name == name {
			if v.Slug == "" {
				return "", fmt.Errorf("volume %s has no claim yet", name)
			}
			return v.Slug, nil
		}
	}
	return "", fmt.Errorf("no volume named %s", name)
}

// ServiceImage is what Meshploy runs this workload from - the registry name,
// where a locally built image was carried into the built-in registry.
func (a ClientAPI) ServiceImage(projectID, serviceID string) (string, error) {
	svc, err := a.C.GetService(a.OrgID, projectID, serviceID)
	if err != nil {
		return "", err
	}
	if svc.Image == "" {
		return "", fmt.Errorf("%s has no image", svc.Name)
	}
	return svc.Image, nil
}

// RunningPod is the pod a service is running right now.
//
// Ready, not merely present: a restore executed in a container that is still
// starting fails in ways that read like a broken dump.
func (a ClientAPI) RunningPod(projectID, serviceID string) (string, error) {
	pods, err := a.C.ListPods(a.OrgID, projectID, serviceID)
	if err != nil {
		return "", err
	}
	for _, p := range pods {
		if p.Ready && p.Phase == "Running" {
			return p.Name, nil
		}
	}
	return "", fmt.Errorf("no ready pod to restore into yet")
}

// HTTPProbe checks a moved domain answers through the edge that is still
// terminating TLS for it - Dokploy's, until cutover.
//
// It asks for the hostname over plain HTTP against the host, because that is
// the path the switch changed: the edge terminates TLS and forwards to
// Meshploy's proxy. Any answer at all is a pass: a 401 or a 302 is the
// application responding, and a migration has no business deciding which status
// codes an app is allowed to return.
//
// The one answer that means nothing is the edge's own redirect to HTTPS, which
// every hostname gets before any backend is consulted: the probe follows it
// back to the same edge over TLS, the request that reaches the application.
type HTTPProbe struct {
	// Addr is where the edge listens, "127.0.0.1:80" unless something else
	// holds the port.
	Addr string
	// TLSAddr is where the same edge terminates TLS. Empty uses Addr's host on
	// port 443.
	TLSAddr string
	Timeout time.Duration
	// Window is how long a domain has to start answering. An edge that has just
	// taken the ports is still opening listeners and may be issuing a
	// certificate, and a proxy that has just been told about a route serves it
	// on its next refresh - so the first request after a change is not the
	// answer, and a single one turned "not yet" into "this move failed".
	Window time.Duration
	// Interval is how often it asks inside that window.
	Interval time.Duration
}

// probeWindow and probeInterval bound the wait: long enough for an edge to come
// up and a route cache to refresh, short enough that a domain which is really
// down is reported while the operator is still watching.
const (
	probeWindow   = 90 * time.Second
	probeInterval = 2 * time.Second
)

// errBareNotFound is the page an edge gives for a hostname it does not know
// yet. An application written in Go gives the very same one, so it only counts
// as "not yet" for notFoundPatience.
var errBareNotFound = errors.New("the edge does not know this hostname yet")

const notFoundPatience = 15 * time.Second

func bareNotFound(resp *http.Response) bool {
	if resp.StatusCode != http.StatusNotFound {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	return strings.TrimSpace(string(body)) == "404 page not found"
}

func (p HTTPProbe) Probe(hostname string) error {
	window, interval := p.Window, p.Interval
	if window == 0 {
		window = probeWindow
	}
	if interval <= 0 {
		interval = probeInterval
	}
	deadline := time.Now().Add(window)
	settled := time.Now().Add(min(window, notFoundPatience))
	for {
		err := p.probeOnce(hostname)
		if errors.Is(err, errBareNotFound) && !time.Now().Before(settled) {
			return nil
		}
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(interval)
	}
}

func (p HTTPProbe) probeOnce(hostname string) error {
	addr := p.Addr
	if addr == "" {
		addr = "127.0.0.1:80"
	}
	timeout := p.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/", nil)
	if err != nil {
		return err
	}
	req.Host = hostname
	resp, err := (&http.Client{
		Timeout: timeout,
		// A redirect to HTTPS is the edge doing its job, not an answer to
		// follow: following it would test DNS and certificates, which have not
		// moved yet.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("the edge answered %s", resp.Status)
	}
	if bareNotFound(resp) {
		return errBareNotFound
	}
	if !redirectsToHTTPS(resp) {
		return nil
	}
	return p.probeTLS(hostname, timeout)
}

// redirectsToHTTPS reports whether this is the edge sending the caller to TLS,
// rather than the application redirecting somewhere of its own.
func redirectsToHTTPS(resp *http.Response) bool {
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return false
	}
	return strings.HasPrefix(strings.ToLower(resp.Header.Get("Location")), "https://")
}

// probeTLS asks the same edge for the hostname over TLS.
//
// The certificate is not checked. The connection is to this host, the name is
// carried in SNI so the edge picks the right certificate, and what is being
// tested is whether the application answers - not whether the certificate the
// edge already had is still valid.
func (p HTTPProbe) probeTLS(hostname string, timeout time.Duration) error {
	addr := p.TLSAddr
	if addr == "" {
		host := p.Addr
		if host == "" {
			host = "127.0.0.1:80"
		}
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		addr = net.JoinHostPort(host, "443")
	}
	req, err := http.NewRequest(http.MethodGet, "https://"+addr+"/", nil)
	if err != nil {
		return err
	}
	req.Host = hostname
	resp, err := (&http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			ServerName:         hostname,
			InsecureSkipVerify: true, //nolint:gosec // testing the app, over loopback
		}},
	}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("the edge answered %s", resp.Status)
	}
	if bareNotFound(resp) {
		return errBareNotFound
	}
	return nil
}

// SetEdgeFallback tells the gateway's proxy where the old edge now listens,
// and which domains it still serves.
func (a ClientAPI) SetEdgeFallback(upstream string, hostnames []string) error {
	return a.C.SetEdgeFallback(a.OrgID, upstream, hostnames)
}

// ClearEdgeFallback stops the proxy sending anything to the old edge.
func (a ClientAPI) ClearEdgeFallback() error {
	return a.C.ClearEdgeFallback(a.OrgID)
}

// AddRouteTarget adds a path to an existing route, for a second path on a
// hostname: Dokploy keeps one domain row per path, Meshploy one route per
// hostname.
func (a ClientAPI) AddRouteTarget(projectID, routeID string, spec RouteSpec) (string, error) {
	body := client.CreateRouteBody{ServiceID: &spec.ServiceID, Path: spec.Path, StripPath: spec.StripPath}
	if spec.Port != 0 {
		port := spec.Port
		body.TargetPort = &port
	}
	if err := a.C.AddRouteTarget(a.OrgID, projectID, routeID, body); err != nil {
		return "", err
	}
	return routeID, nil
}
