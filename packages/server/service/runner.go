package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/scaleset"
)

// CI runners: a pool keeps up to its maximum of ephemeral GitHub Actions
// runners on the workspace's machines. GitHub knows the pool as a runner
// scale set; one listener per pool long-polls it (outbound only, so an
// install with no public address works too), writes each job's progress to
// the pool's history, and learns how many jobs the pool has. Each runner is a
// Job registered by a single-use config and gone after its one job.

// RunnerService runs the pools.
type RunnerService struct {
	db  *gorm.DB
	k8s kubernetes.Interface // nil without a cluster: pools listen, runners cannot start

	// api makes a pool's connection to GitHub; replaced in tests.
	api func(pool *db.RunnerPool, app *db.GitIntegration) runnerAPI

	// k3s holds new runners while the cluster's k3s is upgraded.
	k3s *K3sHold

	// held stops the controller starting listeners, for tests that drive one
	// themselves.
	held atomic.Bool

	mu        sync.Mutex
	listeners map[uuid.UUID]*poolListener
	tokens    map[uuid.UUID]cachedToken
	kick      chan struct{}
}

type cachedToken struct {
	token   string
	expires time.Time
}

// poolListener is one pool's running listener.
type poolListener struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu    sync.Mutex
	stats *scaleset.Statistics
}

// runnerAPI is what a pool needs from GitHub.
type runnerAPI interface {
	DefaultRunnerGroup(ctx context.Context) (int, error)
	ScaleSet(ctx context.Context, groupID int, name string) (*scaleset.ScaleSet, error)
	CreateScaleSet(ctx context.Context, s scaleset.ScaleSet) (*scaleset.ScaleSet, error)
	DeleteScaleSet(ctx context.Context, id int) error
	JITConfig(ctx context.Context, scaleSetID int, name, workFolder string) (*scaleset.JITConfig, error)
	RemoveRunner(ctx context.Context, runnerID int64) error
	OpenSession(ctx context.Context, scaleSetID int, owner string) (runnerSession, error)
}

// runnerSession is a listener's message session.
type runnerSession interface {
	Statistics() *scaleset.Statistics
	Next(ctx context.Context, lastID, maxCapacity int) (*scaleset.Message, error)
	AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error)
	Ack(ctx context.Context, messageID int) error
	Close(ctx context.Context) error
}

// gitHubRunnerAPI is the real connection.
type gitHubRunnerAPI struct{ *scaleset.Client }

func (a gitHubRunnerAPI) OpenSession(ctx context.Context, scaleSetID int, owner string) (runnerSession, error) {
	return a.Client.OpenSession(ctx, scaleSetID, owner)
}

func newRunnerService(gdb *gorm.DB, k8s kubernetes.Interface) *RunnerService {
	s := &RunnerService{
		db:        gdb,
		k8s:       k8s,
		listeners: map[uuid.UUID]*poolListener{},
		tokens:    map[uuid.UUID]cachedToken{},
		kick:      make(chan struct{}, 1),
	}
	s.api = func(pool *db.RunnerPool, app *db.GitIntegration) runnerAPI {
		id := app.ID
		appID, key, installation := app.GHAppID, string(app.GHPrivateKey), string(app.InstallationID)
		return gitHubRunnerAPI{scaleset.New(scaleset.Scope{Owner: pool.Owner, Repo: pool.Repo}, func(context.Context) (string, error) {
			return s.installationToken(id, appID, key, installation)
		}, nil)}
	}
	return s
}

// installationToken is the runners App's installation token, minted once and
// kept until ten minutes before GitHub's hour runs out.
func (s *RunnerService) installationToken(id uuid.UUID, appID, key, installation string) (string, error) {
	s.mu.Lock()
	t, ok := s.tokens[id]
	s.mu.Unlock()
	if ok && time.Now().Before(t.expires) {
		return t.token, nil
	}
	tok, err := getInstallationToken(appID, key, installation)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.tokens[id] = cachedToken{token: tok, expires: time.Now().Add(50 * time.Minute)}
	s.mu.Unlock()
	return tok, nil
}

// ─── Pools ─────────────────────────────────────────────────────────────────

// RunnerPoolInput is a pool to create.
type RunnerPoolInput struct {
	Name             string
	GitIntegrationID uuid.UUID
	Repo             string // empty: the whole organisation
	MaxConcurrent    int
	Nodes            []string
	Sandboxed        bool
	Size             string // small, standard (the default) or large
}

// A pool's name is the label workflows ask for, and names its runners.
var runnerPoolName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// MaxRunnersPerPool bounds a pool's maximum.
const MaxRunnersPerPool = 50

var (
	ErrRunnerPoolNotFound = errors.New("runner pool not found")
	ErrRunnerPoolName     = errors.New("a pool's name is 1 to 32 lowercase letters, digits and hyphens, starting and ending with a letter or digit; workflows ask for it with runs-on")
	ErrRunnerPoolTaken    = errors.New("this workspace already has a pool with that name")
	// ErrRunnerNameInUse is a name GitHub already has a runner group for in
	// the organisation, made by another install or by hand: a pool taking it
	// would share that group's jobs, and removing the pool would delete it.
	ErrRunnerNameInUse    = errors.New("the GitHub organisation already has runners with this name, from another install or set up by hand. Choose another name")
	ErrRunnerAppNotReady  = errors.New("the runners GitHub App is not installed yet: finish installing it on GitHub")
	ErrRunnerNoCluster    = errors.New("this workspace has no cluster to run runners on yet")
	ErrRunnerNotListening = errors.New("the pool is not connected to GitHub yet; try again in a moment")
)

// CreatePool adds a pool for a runners App. GitHub learns of it when its
// listener starts, within seconds.
func (s *RunnerService) CreatePool(ctx context.Context, orgID uuid.UUID, in RunnerPoolInput) (*db.RunnerPool, error) {
	if !runnerPoolName.MatchString(in.Name) {
		return nil, ErrRunnerPoolName
	}
	if _, ok := appk8s.RunnerSizes[in.Size]; in.Size != "" && !ok {
		return nil, fmt.Errorf("%w: a runner is small, standard or large", ErrInvalidRunnerInput)
	}
	if in.MaxConcurrent == 0 {
		in.MaxConcurrent = 2
	}
	if in.MaxConcurrent < 1 || in.MaxConcurrent > MaxRunnersPerPool {
		return nil, fmt.Errorf("%w: at most %d runners at once", ErrInvalidRunnerInput, MaxRunnersPerPool)
	}
	if err := requireFeature(ctx, s.db, orgID, FeatureRunners); err != nil {
		return nil, err
	}
	var app db.GitIntegration
	err := s.db.WithContext(ctx).Where("id = ? AND organization_id = ? AND purpose = ?", in.GitIntegrationID, orgID, db.GitPurposeRunners).First(&app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrGitIntegrationNotFound
	}
	if err != nil {
		return nil, err
	}
	if string(app.InstallationID) == "" {
		return nil, ErrRunnerAppNotReady
	}
	pool := &db.RunnerPool{
		OrganizationID:   orgID,
		Name:             in.Name,
		GitIntegrationID: app.ID,
		// The App's name is the account it was installed on.
		Owner:         app.Name,
		Repo:          in.Repo,
		MaxConcurrent: in.MaxConcurrent,
		Nodes:         cleanNodes(in.Nodes),
		Size:          appk8s.SizeOf(in.Size).Name,
		Sandboxed:     in.Sandboxed,
		Enabled:       true,
	}
	// Asked now so the person choosing the name hears at once; a GitHub that
	// does not answer leaves the check to the pool's first connection.
	if api := s.api(pool, &app); api != nil {
		if group, err := api.DefaultRunnerGroup(ctx); err == nil {
			if set, err := api.ScaleSet(ctx, group, pool.Name); err == nil && set != nil {
				return nil, ErrRunnerNameInUse
			}
		}
	}
	if err := s.db.WithContext(ctx).Create(pool).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || isUniqueViolation(err) {
			return nil, ErrRunnerPoolTaken
		}
		return nil, err
	}
	s.Kick()
	go s.prePull(context.WithoutCancel(ctx))
	return pool, nil
}

// ErrInvalidRunnerInput is a pool setting out of range.
var ErrInvalidRunnerInput = errors.New("invalid runner pool")

// RunnerPoolFields is a pool's stored fields without db.RunnerPool's methods.
// The view embeds it rather than db.RunnerPool because Huma puts a $schema
// field before a response's own, and Go cannot make a struct type at run time
// whose embedded field has methods unless it comes first.
type RunnerPoolFields db.RunnerPool

// RunnerPoolView is a pool with what is happening in it now.
type RunnerPoolView struct {
	RunnerPoolFields
	// Listening is whether its listener holds GitHub's session now.
	Listening bool `json:"listening"`
	// Assigned and Running are GitHub's counts at the last message: jobs given
	// to the pool, waiting or running, and those running.
	Assigned int `json:"assigned"`
	Running  int `json:"running"`
	// Runners is the runner Jobs in the cluster that have not finished, and
	// Placement how many of their pods each machine holds now.
	Runners   int            `json:"runners"`
	Placement map[string]int `json:"placement"`
	// Fits is how many of its runners each machine it may use could run at
	// once, from what the machine has free, and Capacity their sum: more than
	// the pool's maximum never runs, fewer means jobs wait for room.
	Fits     map[string]int `json:"fits"`
	Capacity int            `json:"capacity"`
}

// ListPools returns the org's pools, with their state now.
func (s *RunnerService) ListPools(ctx context.Context, orgID uuid.UUID) ([]RunnerPoolView, error) {
	var pools []db.RunnerPool
	if err := s.db.WithContext(ctx).Where("organization_id = ?", orgID).Order("name").Find(&pools).Error; err != nil {
		return nil, err
	}
	out := make([]RunnerPoolView, 0, len(pools))
	for _, p := range pools {
		out = append(out, s.view(ctx, p))
	}
	return out, nil
}

// GetPool returns one of the org's pools.
func (s *RunnerService) GetPool(ctx context.Context, orgID, poolID uuid.UUID) (*RunnerPoolView, error) {
	p, err := s.pool(ctx, orgID, poolID)
	if err != nil {
		return nil, err
	}
	v := s.view(ctx, *p)
	return &v, nil
}

func (s *RunnerService) pool(ctx context.Context, orgID, poolID uuid.UUID) (*db.RunnerPool, error) {
	var p db.RunnerPool
	err := s.db.WithContext(ctx).Where("id = ? AND organization_id = ?", poolID, orgID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRunnerPoolNotFound
	}
	return &p, err
}

func (s *RunnerService) view(ctx context.Context, p db.RunnerPool) RunnerPoolView {
	v := RunnerPoolView{RunnerPoolFields: RunnerPoolFields(p)}
	s.mu.Lock()
	l := s.listeners[p.ID]
	s.mu.Unlock()
	if l != nil {
		l.mu.Lock()
		if l.stats != nil {
			v.Listening = true
			v.Assigned, v.Running = l.stats.TotalAssignedJobs, l.stats.TotalRunningJobs
		}
		l.mu.Unlock()
	}
	v.Placement = map[string]int{}
	if s.k8s != nil {
		if placed, err := appk8s.PoolPlacement(ctx, s.k8s, p.ID.String()); err == nil {
			v.Placement = placed
		}
		if jobs, err := appk8s.PoolRunners(ctx, s.k8s, p.ID.String()); err == nil {
			for _, j := range jobs {
				if j.Status.CompletionTime == nil && j.Status.Failed == 0 {
					v.Runners++
				}
			}
		}
		machines := p.Nodes
		if len(machines) == 0 {
			machines, _ = appk8s.RunnerNodes(ctx, s.k8s)
		}
		if fits, err := appk8s.Fits(ctx, s.k8s, machines, p.ID.String(), appk8s.SizeOf(p.Size)); err == nil {
			v.Fits = fits
			for _, n := range fits {
				v.Capacity += n
			}
		}
	}
	if v.Fits == nil {
		v.Fits = map[string]int{}
	}
	return v
}

// DeletePool stops a pool, removes its scale set from GitHub and its runners
// from the cluster, and forgets its history.
func (s *RunnerService) DeletePool(ctx context.Context, orgID, poolID uuid.UUID) error {
	p, err := s.pool(ctx, orgID, poolID)
	if err != nil {
		return err
	}
	s.stopListener(p.ID)
	if p.ScaleSetID != 0 {
		if app, err := s.app(ctx, p); err == nil {
			if err := s.api(p, app).DeleteScaleSet(ctx, p.ScaleSetID); err != nil {
				log.Printf("runners: pool %s: remove its scale set from GitHub: %v", p.Name, err)
			}
		}
	}
	if s.k8s != nil {
		if err := appk8s.DeletePoolRunners(ctx, s.k8s, p.ID.String()); err != nil {
			log.Printf("runners: pool %s: remove its runners: %v", p.Name, err)
		}
	}
	return s.db.WithContext(ctx).Delete(p).Error
}

func (s *RunnerService) app(ctx context.Context, p *db.RunnerPool) (*db.GitIntegration, error) {
	var app db.GitIntegration
	if err := s.db.WithContext(ctx).First(&app, "id = ?", p.GitIntegrationID).Error; err != nil {
		return nil, err
	}
	return &app, nil
}

// RunnerPoolUpdate is what may change on a pool; nil leaves it as it is.
type RunnerPoolUpdate struct {
	MaxConcurrent *int
	Nodes         *[]string
	Sandboxed     *bool
	Enabled       *bool
	Size          *string
}

// UpdatePool changes a pool's maximum, machines, sandboxing or whether it
// runs. Runners already started keep the machine they are on; new ones follow
// the change.
func (s *RunnerService) UpdatePool(ctx context.Context, orgID, poolID uuid.UUID, in RunnerPoolUpdate) (*db.RunnerPool, error) {
	p, err := s.pool(ctx, orgID, poolID)
	if err != nil {
		return nil, err
	}
	updates := map[string]any{}
	if in.MaxConcurrent != nil {
		if *in.MaxConcurrent < 1 || *in.MaxConcurrent > MaxRunnersPerPool {
			return nil, fmt.Errorf("%w: at most %d runners at once", ErrInvalidRunnerInput, MaxRunnersPerPool)
		}
		updates["max_concurrent"] = *in.MaxConcurrent
	}
	if in.Nodes != nil {
		p.Nodes = cleanNodes(*in.Nodes)
		if err := s.db.WithContext(ctx).Model(p).Select("nodes").Updates(p).Error; err != nil {
			return nil, err
		}
	}
	if in.Sandboxed != nil {
		updates["sandboxed"] = *in.Sandboxed
	}
	if in.Size != nil {
		if _, ok := appk8s.RunnerSizes[*in.Size]; !ok {
			return nil, fmt.Errorf("%w: a runner is small, standard or large", ErrInvalidRunnerInput)
		}
		updates["size"] = *in.Size
	}
	if in.Enabled != nil {
		updates["enabled"] = *in.Enabled
	}
	if len(updates) > 0 {
		if err := s.db.WithContext(ctx).Model(p).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	if in.Enabled != nil && !*in.Enabled {
		s.stopListener(p.ID)
	} else if in.MaxConcurrent != nil {
		// The listener reports the maximum on every poll: a new session takes
		// the new one at once.
		s.stopListener(p.ID)
	}
	s.Kick()
	go s.prePull(context.WithoutCancel(ctx))
	return s.pool(ctx, orgID, poolID)
}

// cleanNodes drops empty and repeated machine names.
func cleanNodes(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, n := range in {
		n = strings.TrimSpace(n)
		if n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// RunnerJobQuery picks part of a pool's jobs. Open jobs (waiting or running)
// come oldest first; finished ones newest first by when they finished, a page
// at a time.
type RunnerJobQuery struct {
	Open bool
	// Limit is the page's size (default 50, at most 200).
	Limit int
	// Before continues after the last job of a page (its Next).
	Before string
	// After returns only jobs finished since then: what a page that is
	// already showing the newest asks for, to add new ones on top.
	After *time.Time
	// Filters: "owner/repo", a result, a machine.
	Repo, Result, Node string
}

// RunnerJobPage is a page of jobs and the cursor to the next, empty at the end.
type RunnerJobPage struct {
	Jobs []db.RunnerJob `json:"jobs"`
	Next string         `json:"next,omitempty"`
}

// ErrRunnerCursor is a cursor that is not one this API gave.
var ErrRunnerCursor = errors.New("not a cursor from a previous page")

// ListJobs reads a pool's jobs, filtered and a page at a time.
func (s *RunnerService) ListJobs(ctx context.Context, orgID, poolID uuid.UUID, q RunnerJobQuery) (*RunnerJobPage, error) {
	if _, err := s.pool(ctx, orgID, poolID); err != nil {
		return nil, err
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > 200 {
		q.Limit = 200
	}
	tx := s.db.WithContext(ctx).Where("pool_id = ?", poolID)
	if q.Open {
		jobs := make([]db.RunnerJob, 0)
		if err := tx.Where("result = ''").Order("created_at").Limit(q.Limit).Find(&jobs).Error; err != nil {
			return nil, err
		}
		s.liveRunnerStates(ctx, poolID, jobs)
		return &RunnerJobPage{Jobs: jobs}, nil
	}
	tx = tx.Where("result <> '' AND finished_at IS NOT NULL")
	if q.Repo != "" {
		owner, repo, _ := strings.Cut(q.Repo, "/")
		tx = tx.Where("owner = ? AND repo = ?", owner, repo)
	}
	if q.Result != "" {
		tx = tx.Where("result = ?", q.Result)
	}
	if q.Node != "" {
		tx = tx.Where("node_name = ?", q.Node)
	}
	if q.After != nil {
		tx = tx.Where("finished_at > ?", *q.After)
	}
	if q.Before != "" {
		at, id, err := parseJobCursor(q.Before)
		if err != nil {
			return nil, err
		}
		tx = tx.Where("(finished_at, id) < (?, ?)", at, id)
	}
	jobs := make([]db.RunnerJob, 0, q.Limit+1)
	if err := tx.Order("finished_at DESC, id DESC").Limit(q.Limit + 1).Find(&jobs).Error; err != nil {
		return nil, err
	}
	page := &RunnerJobPage{Jobs: jobs}
	if len(jobs) > q.Limit {
		page.Jobs = jobs[:q.Limit]
		last := page.Jobs[q.Limit-1]
		page.Next = last.FinishedAt.UTC().Format(time.RFC3339Nano) + "_" + last.ID.String()
	}
	return page, nil
}

func parseJobCursor(c string) (time.Time, uuid.UUID, error) {
	at, id, ok := strings.Cut(c, "_")
	if !ok {
		return time.Time{}, uuid.Nil, ErrRunnerCursor
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, uuid.Nil, ErrRunnerCursor
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return time.Time{}, uuid.Nil, ErrRunnerCursor
	}
	return t, u, nil
}

// RunnerPoolSummary is a pool's last 24 hours, counted in the database so a
// busy pool's numbers are whole, and what its history may be filtered by.
type RunnerPoolSummary struct {
	Jobs   int `json:"jobs"`
	Failed int `json:"failed"`
	// MedianWait and MedianRun are seconds; nil before any job finished.
	MedianWait *float64 `json:"median_wait,omitempty"`
	MedianRun  *float64 `json:"median_run,omitempty"`
	// RunMinutes is the jobs' running time: minutes not run on hosted runners.
	RunMinutes int `json:"run_minutes"`
	// ByNode is the last 24 hours' jobs per machine.
	ByNode map[string]int `json:"by_node"`
	// Repos, Results and Nodes are the values the kept history holds.
	Repos   []string `json:"repos"`
	Results []string `json:"results"`
	Nodes   []string `json:"nodes"`
}

// Summary counts a pool's last 24 hours and lists its filters.
func (s *RunnerService) Summary(ctx context.Context, orgID, poolID uuid.UUID) (*RunnerPoolSummary, error) {
	if _, err := s.pool(ctx, orgID, poolID); err != nil {
		return nil, err
	}
	out := &RunnerPoolSummary{Repos: []string{}, Results: []string{}, Nodes: []string{}}
	var row struct {
		Jobs, Failed int
		MedianWait   *float64
		MedianRun    *float64
		RunSeconds   *float64
	}
	err := s.db.WithContext(ctx).Raw(`
		SELECT count(*) AS jobs,
		       count(*) FILTER (WHERE result = 'failed') AS failed,
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM started_at - queued_at)) AS median_wait,
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM finished_at - started_at)) AS median_run,
		       sum(EXTRACT(EPOCH FROM finished_at - started_at)) AS run_seconds
		FROM runner_jobs
		WHERE pool_id = ? AND result <> '' AND finished_at > ?`, poolID, time.Now().Add(-24*time.Hour)).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	out.Jobs, out.Failed, out.MedianWait, out.MedianRun = row.Jobs, row.Failed, row.MedianWait, row.MedianRun
	if row.RunSeconds != nil {
		out.RunMinutes = int(*row.RunSeconds/60 + 0.5)
	}
	var perNode []struct {
		NodeName string
		N        int
	}
	if err := s.db.WithContext(ctx).Model(&db.RunnerJob{}).Select("node_name, count(*) AS n").
		Where("pool_id = ? AND result <> '' AND node_name <> '' AND finished_at > ?", poolID, time.Now().Add(-24*time.Hour)).
		Group("node_name").Scan(&perNode).Error; err != nil {
		return nil, err
	}
	out.ByNode = map[string]int{}
	for _, n := range perNode {
		out.ByNode[n.NodeName] = n.N
	}
	base := s.db.WithContext(ctx).Model(&db.RunnerJob{}).Where("pool_id = ? AND result <> ''", poolID)
	if err := base.Session(&gorm.Session{}).Distinct().Order("1").Pluck("owner || '/' || repo", &out.Repos).Error; err != nil {
		return nil, err
	}
	if err := base.Session(&gorm.Session{}).Distinct().Order("result").Pluck("result", &out.Results).Error; err != nil {
		return nil, err
	}
	if err := base.Session(&gorm.Session{}).Where("node_name <> ''").Distinct().Order("node_name").Pluck("node_name", &out.Nodes).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// liveRunnerStates fills in, for open jobs GitHub has not said started,
// what the pool's runners are doing: each such job, oldest first, is matched
// to a runner no started job holds, oldest first. A runner takes the job it
// was started for, so the match is right while jobs are few, and a runner
// is shown starting or running, never a job that has none.
func (s *RunnerService) liveRunnerStates(ctx context.Context, poolID uuid.UUID, jobs []db.RunnerJob) {
	if s.k8s == nil {
		return
	}
	live, err := appk8s.PoolLiveRunners(ctx, s.k8s, poolID.String())
	if err != nil || len(live) == 0 {
		return
	}
	held := map[string]bool{}
	for _, j := range jobs {
		if j.RunnerName != "" {
			held[j.RunnerName] = true
		}
	}
	free := live[:0]
	for _, r := range live {
		if !held[r.Name] {
			free = append(free, r)
		}
	}
	for i := range jobs {
		if jobs[i].StartedAt != nil || len(free) == 0 {
			continue
		}
		r := free[0]
		free = free[1:]
		jobs[i].RunnerState = "starting"
		if r.Running {
			jobs[i].RunnerState = "running"
		}
		jobs[i].NodeName = r.Node
	}
}

// RunnerJobsKept is how long a finished job stays in its pool's history.
const RunnerJobsKept = 30 * 24 * time.Hour

// pruneJobs deletes finished jobs older than RunnerJobsKept, and open ones a
// month older still, which GitHub will never finish now.
func (s *RunnerService) pruneJobs(ctx context.Context) {
	cut := time.Now().Add(-RunnerJobsKept)
	if err := s.db.WithContext(ctx).Where("(result <> '' AND finished_at < ?) OR (result = '' AND created_at < ?)", cut, cut.Add(-RunnerJobsKept)).
		Delete(&db.RunnerJob{}).Error; err != nil {
		log.Printf("runners: prune job history: %v", err)
	}
}

// ─── Runners ───────────────────────────────────────────────────────────────

// StartRunner starts one runner for a pool now, registered by a single-use
// config, which takes the next job GitHub gives the pool and then exits. It
// returns the runner's name.
func (s *RunnerService) StartRunner(ctx context.Context, orgID, poolID uuid.UUID) (string, error) {
	if s.k8s == nil {
		return "", ErrRunnerNoCluster
	}
	p, err := s.pool(ctx, orgID, poolID)
	if err != nil {
		return "", err
	}
	if p.ScaleSetID == 0 {
		return "", ErrRunnerNotListening
	}
	app, err := s.app(ctx, p)
	if err != nil {
		return "", err
	}
	return s.startRunner(ctx, p, s.api(p, app))
}

// startRunner mints a single-use config for a new runner and starts its Job.
func (s *RunnerService) startRunner(ctx context.Context, p *db.RunnerPool, api runnerAPI) (string, error) {
	name := runnerName(p.Name)
	cfg, err := api.JITConfig(ctx, p.ScaleSetID, name, "_work")
	if err != nil {
		return "", fmt.Errorf("get a runner config from GitHub: %w", err)
	}
	runtime := ""
	if p.Sandboxed {
		runtime = appk8s.SandboxRuntimeClass
	}
	var runnerID int64
	if cfg.Runner != nil {
		runnerID = cfg.Runner.ID
	}
	err = appk8s.StartRunner(ctx, s.k8s, appk8s.RunnerParams{
		Name: name, PoolID: p.ID.String(), Image: p.Image, JITConfig: cfg.Encoded, RunnerID: runnerID,
		Nodes: p.Nodes, RuntimeClass: runtime, Size: appk8s.SizeOf(p.Size),
	})
	if err != nil {
		return "", fmt.Errorf("start the runner: %w", err)
	}
	return name, nil
}

// runnerName is a pool's name and a random suffix: unique, and a valid Job
// name (63 characters at most).
func runnerName(pool string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return pool + "-" + hex.EncodeToString(b)
}

// ─── Listeners ─────────────────────────────────────────────────────────────

// Kick makes the controller look at the pools now rather than at its next
// tick.
func (s *RunnerService) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Start keeps one listener running for every enabled pool whose App is
// installed, and stops those of pools gone or disabled.
func (s *RunnerService) Start(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	var pulled, pruned time.Time
	for {
		s.reconcileListeners(ctx)
		if time.Since(pulled) > appk8s.PullEvery() {
			s.prePull(ctx)
			pulled = time.Now()
		}
		if time.Since(pruned) > 24*time.Hour {
			s.pruneJobs(ctx)
			pruned = time.Now()
		}
		select {
		case <-ctx.Done():
			s.mu.Lock()
			for id := range s.listeners {
				s.listeners[id].cancel()
			}
			s.mu.Unlock()
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

func (s *RunnerService) reconcileListeners(ctx context.Context) {
	if s.held.Load() {
		return
	}
	var pools []db.RunnerPool
	if err := s.db.WithContext(ctx).
		Joins("JOIN git_integrations ON git_integrations.id = runner_pools.git_integration_id").
		Where("runner_pools.enabled AND git_integrations.installation_id <> ''").
		Find(&pools).Error; err != nil {
		return
	}
	want := map[uuid.UUID]db.RunnerPool{}
	for _, p := range pools {
		want[p.ID] = p
	}
	s.mu.Lock()
	var stop []uuid.UUID
	for id := range s.listeners {
		if _, ok := want[id]; !ok {
			stop = append(stop, id)
		}
	}
	var start []db.RunnerPool
	for id, p := range want {
		if _, ok := s.listeners[id]; !ok {
			start = append(start, p)
		}
	}
	s.mu.Unlock()
	for _, id := range stop {
		s.stopListener(id)
	}
	for _, p := range start {
		s.startListener(ctx, p)
	}
}

// prePull puts every enabled pool's runner image on the machines the pool may
// use, so a runner starts without downloading it.
func (s *RunnerService) prePull(ctx context.Context) {
	if s.k8s == nil || s.held.Load() {
		return
	}
	var pools []db.RunnerPool
	if err := s.db.WithContext(ctx).Where("enabled").Find(&pools).Error; err != nil || len(pools) == 0 {
		return
	}
	nodes, err := appk8s.RunnerNodes(ctx, s.k8s)
	if err != nil {
		return
	}
	want := map[[2]string]bool{}
	for _, p := range pools {
		if len(p.Nodes) > 0 {
			for _, n := range p.Nodes {
				want[[2]string{n, p.Image}] = true
			}
			continue
		}
		for _, n := range nodes {
			want[[2]string{n, p.Image}] = true
		}
	}
	for k := range want {
		if err := appk8s.PrePullRunnerImage(ctx, s.k8s, k[0], k[1]); err != nil {
			log.Printf("runners: pull the runner image on %s: %v", k[0], err)
		}
	}
}

func (s *RunnerService) startListener(parent context.Context, p db.RunnerPool) {
	ctx, cancel := context.WithCancel(parent)
	l := &poolListener{cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.listeners[p.ID] = l
	s.mu.Unlock()
	go func() {
		defer close(l.done)
		s.listen(ctx, p.ID, l)
	}()
}

// Stop ends every pool's listener and waits up to wait for them to close
// their sessions with GitHub, so the next API to start can listen at once.
func (s *RunnerService) Stop(wait time.Duration) {
	s.held.Store(true)
	s.mu.Lock()
	var all []*poolListener
	for id, l := range s.listeners {
		l.cancel()
		all = append(all, l)
		delete(s.listeners, id)
	}
	s.mu.Unlock()
	deadline := time.After(wait)
	for _, l := range all {
		select {
		case <-l.done:
		case <-deadline:
			return
		}
	}
}

func (s *RunnerService) stopListener(id uuid.UUID) {
	s.mu.Lock()
	l := s.listeners[id]
	delete(s.listeners, id)
	s.mu.Unlock()
	if l != nil {
		l.cancel()
		<-l.done
	}
}

// listen holds a pool's session for as long as ctx lives, starting over
// after any failure. Only one API process listens to a pool: the one holding
// its advisory lock.
func (s *RunnerService) listen(ctx context.Context, poolID uuid.UUID, l *poolListener) {
	for ctx.Err() == nil {
		release, ok := s.lockPool(ctx, poolID)
		if !ok {
			wait(ctx, time.Minute) // another API process listens to it
			continue
		}
		err := s.session(ctx, poolID, l)
		release()
		l.mu.Lock()
		l.stats = nil
		l.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		s.recordError(poolID, err)
		backoff := 30 * time.Second
		if errors.Is(err, scaleset.ErrSessionConflict) {
			backoff = time.Minute
		}
		wait(ctx, backoff)
	}
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// lockPool takes the pool's advisory lock on a connection of its own, held
// until release.
func (s *RunnerService) lockPool(ctx context.Context, poolID uuid.UUID) (release func(), ok bool) {
	sqlDB, err := s.db.DB()
	if err != nil {
		return nil, false
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, false
	}
	key := "meshploy-runner-pool:" + poolID.String()
	var got bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 0))", key).Scan(&got); err != nil || !got {
		conn.Close()
		return nil, false
	}
	return func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(c, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", key)
		conn.Close()
	}, true
}

// session is one session's life: make sure the scale set exists, open the
// session, then poll until something fails or ctx ends.
func (s *RunnerService) session(ctx context.Context, poolID uuid.UUID, l *poolListener) error {
	var p db.RunnerPool
	if err := s.db.WithContext(ctx).First(&p, "id = ?", poolID).Error; err != nil {
		return err
	}
	app, err := s.app(ctx, &p)
	if err != nil {
		return err
	}
	api := s.api(&p, app)
	scaleSetID, err := s.ensureScaleSet(ctx, api, &p)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	sess, err := api.OpenSession(ctx, scaleSetID, "meshploy-"+host)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sess.Close(c)
	}()
	l.mu.Lock()
	l.stats = sess.Statistics()
	if l.stats == nil {
		l.stats = &scaleset.Statistics{}
	}
	stats := *l.stats
	l.mu.Unlock()
	s.recordError(poolID, nil)
	s.scale(ctx, &p, api, stats)

	last := 0
	for ctx.Err() == nil {
		msg, err := sess.Next(ctx, last, p.MaxConcurrent)
		if err != nil {
			return err
		}
		if msg == nil {
			// Nothing new; the pool's runners are still checked, so one that
			// failed or never took a job is noticed between jobs too.
			l.mu.Lock()
			stats := *l.stats
			l.mu.Unlock()
			s.scale(ctx, &p, api, stats)
			continue
		}
		logRunnerBatch(p.ID, msg)
		// Saved before it is acknowledged: a batch not acknowledged comes
		// back, and writing a job twice changes nothing.
		if err := s.recordJobs(ctx, p.ID, msg.Jobs); err != nil {
			return err
		}
		// A job GitHub offers stays unassigned until the pool takes it.
		// Taking it again when a batch comes back changes nothing.
		if offered := offeredJobs(msg.Jobs); len(offered) > 0 {
			if _, err := sess.AcquireJobs(ctx, offered); err != nil {
				return err
			}
		}
		if msg.Statistics != nil {
			l.mu.Lock()
			l.stats = msg.Statistics
			l.mu.Unlock()
		}
		if err := sess.Ack(context.WithoutCancel(ctx), msg.ID); err != nil {
			return err
		}
		last = msg.ID
		l.mu.Lock()
		stats := *l.stats
		l.mu.Unlock()
		s.scale(ctx, &p, api, stats)
	}
	return nil
}

// offeredJobs is the request ids of a batch's JobAvailable messages.
func offeredJobs(jobs []scaleset.Job) []int64 {
	var ids []int64
	for _, j := range jobs {
		if j.Kind == scaleset.JobAvailable && j.RunnerRequestID != 0 {
			ids = append(ids, j.RunnerRequestID)
		}
	}
	return ids
}

// logRunnerBatch says in one line what a batch carried, by kind and job,
// so what GitHub sent a pool can be read back when a job goes missing.
func logRunnerBatch(poolID uuid.UUID, msg *scaleset.Message) {
	if len(msg.Jobs) == 0 {
		return
	}
	parts := make([]string, 0, len(msg.Jobs))
	for _, j := range msg.Jobs {
		parts = append(parts, fmt.Sprintf("%s %s/%d %s/%s", j.Kind, j.JobID, j.RunnerRequestID, j.Owner, j.Repo))
	}
	assigned := 0
	if msg.Statistics != nil {
		assigned = msg.Statistics.TotalAssignedJobs
	}
	log.Printf("runners: pool %s: message %d, %d assigned: %s", poolID, msg.ID, assigned, strings.Join(parts, "; "))
}

// Scaling follows GitHub's numbers, as ARC does: the pool keeps as many
// runners as it has jobs assigned (waiting or running), up to its maximum.
// Messages are not counted, since they repeat; the statistics are always
// current.
const (
	// runnerFailureHold is how long a runner that failed holds back new ones,
	// so a pool whose image cannot be pulled does not start runners forever.
	runnerFailureHold = 2 * time.Minute
	// runnerIdleLimit is how long a runner may wait without GitHub giving it a
	// job before it is removed, from GitHub too.
	runnerIdleLimit = 15 * time.Minute
)

// scale brings the pool's runners to what GitHub's statistics ask for, and
// removes runners that failed or waited too long. Failures are recorded on
// the pool rather than returned: the listener goes on.
func (s *RunnerService) scale(ctx context.Context, p *db.RunnerPool, api runnerAPI, st scaleset.Statistics) {
	if s.k8s == nil {
		return
	}
	jobs, err := appk8s.PoolRunners(ctx, s.k8s, p.ID.String())
	if err != nil {
		s.recordError(p.ID, fmt.Errorf("read the pool's runners: %w", err))
		return
	}
	live, hold, why := 0, false, ""
	for _, j := range jobs {
		switch appk8s.StateOf(j) {
		case appk8s.RunnerActive:
			if runnerAge(j) > runnerIdleLimit && !s.runnerTookJob(ctx, p.ID, j.Name) {
				s.removeRunner(ctx, api, j.Name, j.Annotations[appk8s.RunnerIDAnnotation])
				continue
			}
			live++
		case appk8s.RunnerFinished:
			// Its job is done and the runner has left GitHub by itself: it goes
			// at once, with everything the job wrote on the machine.
			s.deleteRunnerJob(ctx, j.Name)
		case appk8s.RunnerFailed:
			if runnerAge(j) < runnerFailureHold && !s.runnerTookJob(ctx, p.ID, j.Name) {
				hold = true
				if why == "" {
					why = appk8s.RunnerFailure(ctx, s.k8s, j.Name)
				}
			}
		}
	}
	want := st.TotalAssignedJobs
	if want > p.MaxConcurrent {
		want = p.MaxConcurrent
	}
	if want <= live {
		return
	}
	if hold {
		if why == "" {
			why = "it stopped before taking a job"
		}
		s.recordError(p.ID, fmt.Errorf("a runner failed to start, so new ones wait %s: %s", runnerFailureHold, why))
		return
	}
	if s.k3s.Upgrading() {
		return // GitHub keeps the jobs, and its next message asks again
	}
	for i := live; i < want; i++ {
		if _, err := s.startRunner(ctx, p, api); err != nil {
			s.recordError(p.ID, err)
			return
		}
	}
}

// runnerAge is how long ago a runner's Job was made; one the cluster has not
// stamped yet is new.
func runnerAge(j batchv1.Job) time.Duration {
	if j.CreationTimestamp.IsZero() {
		return 0
	}
	return time.Since(j.CreationTimestamp.Time)
}

// runnerTookJob reports whether GitHub gave the named runner a job.
func (s *RunnerService) runnerTookJob(ctx context.Context, poolID uuid.UUID, runner string) bool {
	var n int64
	s.db.WithContext(ctx).Model(&db.RunnerJob{}).Where("pool_id = ? AND runner_name = ?", poolID, runner).Count(&n)
	return n > 0
}

// deleteRunnerJob deletes a runner's Job and its pod.
func (s *RunnerService) deleteRunnerJob(ctx context.Context, name string) {
	bg := metav1.DeletePropagationBackground
	if err := s.k8s.BatchV1().Jobs(appk8s.RunnerNamespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg}); err != nil && !apierrors.IsNotFound(err) {
		log.Printf("runners: remove finished runner %s: %v", name, err)
	}
}

// removeRunner deletes a runner's Job and unregisters it from GitHub.
func (s *RunnerService) removeRunner(ctx context.Context, api runnerAPI, name, runnerID string) {
	bg := metav1.DeletePropagationBackground
	if err := s.k8s.BatchV1().Jobs(appk8s.RunnerNamespace).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg}); err != nil {
		log.Printf("runners: remove idle runner %s: %v", name, err)
	}
	if id, err := strconv.ParseInt(runnerID, 10, 64); err == nil && id > 0 {
		if err := api.RemoveRunner(ctx, id); err != nil {
			log.Printf("runners: unregister idle runner %s: %v", name, err)
		}
	}
}

// ensureScaleSet finds the pool's scale set on GitHub, or makes it, and keeps
// its id.
func (s *RunnerService) ensureScaleSet(ctx context.Context, api runnerAPI, p *db.RunnerPool) (int, error) {
	group, err := api.DefaultRunnerGroup(ctx)
	if err != nil {
		return 0, err
	}
	set, err := api.ScaleSet(ctx, group, p.Name)
	if err != nil {
		return 0, err
	}
	// A group by this name the pool did not make is someone else's: taking it
	// would share its jobs, and removing the pool would delete it.
	if set != nil && set.ID != p.ScaleSetID {
		return 0, ErrRunnerNameInUse
	}
	if set == nil {
		set, err = api.CreateScaleSet(ctx, scaleset.ScaleSet{
			Name: p.Name, RunnerGroupID: group,
			// The runner image is pinned; a runner never updates itself.
			RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true},
		})
		if err != nil {
			return 0, err
		}
	}
	if set.ID != p.ScaleSetID {
		if err := s.db.WithContext(ctx).Model(p).Update("scale_set_id", set.ID).Error; err != nil {
			return 0, err
		}
		p.ScaleSetID = set.ID
	}
	return set.ID, nil
}

// recordError keeps why the pool's listener last failed, or clears it.
func (s *RunnerService) recordError(poolID uuid.UUID, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	updates := map[string]any{"last_error": "", "last_error_at": nil}
	if err != nil {
		now := time.Now()
		msg := err.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
		updates = map[string]any{"last_error": msg, "last_error_at": &now}
		log.Printf("runners: pool %s: %v", poolID, err)
	}
	s.db.WithContext(ctx).Model(&db.RunnerPool{}).Where("id = ?", poolID).Updates(updates)
}

// recordJobs writes a batch's job messages to the pool's history, one row per
// job, filled in as it is assigned, starts and finishes. Messages can arrive
// twice, out of order, or without the earlier ones (a listener that started
// late), so each fills what it knows and keeps what is already there.
func (s *RunnerService) recordJobs(ctx context.Context, poolID uuid.UUID, jobs []scaleset.Job) error {
	if len(jobs) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, j := range jobs {
			if j.JobID == "" {
				continue
			}
			row := db.RunnerJob{PoolID: poolID, JobID: j.JobID, RunnerRequestID: j.RunnerRequestID}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
			updates := map[string]any{}
			set := func(col, v string) {
				if v != "" {
					updates[col] = gorm.Expr("CASE WHEN "+col+" = '' THEN ? ELSE "+col+" END", v)
				}
			}
			setTime := func(col string, t time.Time) {
				if !t.IsZero() {
					updates[col] = gorm.Expr("COALESCE("+col+", ?)", t)
				}
			}
			if j.RunnerRequestID != 0 {
				updates["runner_request_id"] = j.RunnerRequestID
			}
			set("owner", j.Owner)
			set("repo", j.Repo)
			set("workflow_ref", j.WorkflowRef)
			set("job_name", j.JobName)
			set("event", j.Event)
			if j.WorkflowRunID != 0 {
				updates["workflow_run_id"] = j.WorkflowRunID
			}
			// GitHub leaves the queue time out of some messages: then the time
			// the scale set was given the job, or when the pool first heard of
			// it. The first one written stays.
			queued := j.QueueTime
			if queued.IsZero() {
				queued = j.ScaleSetAssign
			}
			if queued.IsZero() {
				queued = time.Now()
			}
			setTime("queued_at", queued)
			switch j.Kind {
			case scaleset.JobStarted:
				set("runner_name", j.RunnerName)
				started := j.RunnerAssign
				if started.IsZero() {
					started = time.Now()
				}
				setTime("started_at", started)
				if s.k8s != nil && j.RunnerName != "" {
					set("node_name", appk8s.RunnerNode(ctx, s.k8s, j.RunnerName))
				}
			case scaleset.JobCompleted:
				set("runner_name", j.RunnerName)
				if j.Result != "" {
					updates["result"] = j.Result
				}
				finished := j.FinishTime
				if finished.IsZero() {
					finished = time.Now()
				}
				setTime("finished_at", finished)
			}
			if len(updates) == 0 {
				continue
			}
			if err := tx.Model(&db.RunnerJob{}).
				Where("pool_id = ? AND job_id = ?", poolID, j.JobID).
				Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
