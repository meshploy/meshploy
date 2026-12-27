package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	meshdb "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/scaleset"
	"github.com/meshploy/packages/server/service"
)

// fakeRunnerGitHub answers as GitHub's scale set service, from a script.
type fakeRunnerGitHub struct {
	mu        sync.Mutex
	sets      map[string]int
	created   int
	deleted   []int
	jit       []string
	messages  []*scaleset.Message
	acked     []int
	acquired  []int64
	maxAsked  []int
	sessionOn bool
	// block keeps a poll open until its listener stops, as GitHub's long
	// poll does.
	block   bool
	removed []int64
	// opening is the statistics a new session starts with.
	opening scaleset.Statistics
}

func (f *fakeRunnerGitHub) RemoveRunner(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeRunnerGitHub) DefaultRunnerGroup(context.Context) (int, error) { return 1, nil }

func (f *fakeRunnerGitHub) ScaleSet(_ context.Context, _ int, name string) (*scaleset.ScaleSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.sets[name]; ok {
		return &scaleset.ScaleSet{ID: id, Name: name}, nil
	}
	return nil, nil
}

func (f *fakeRunnerGitHub) CreateScaleSet(_ context.Context, s scaleset.ScaleSet) (*scaleset.ScaleSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !s.RunnerSetting.DisableUpdate {
		return nil, errors.New("a pinned runner must not update itself")
	}
	f.created++
	f.sets[s.Name] = 77
	s.ID = 77
	return &s, nil
}

func (f *fakeRunnerGitHub) DeleteScaleSet(_ context.Context, id int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeRunnerGitHub) JITConfig(_ context.Context, scaleSetID int, name, _ string) (*scaleset.JITConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jit = append(f.jit, name)
	return &scaleset.JITConfig{Encoded: "Y29uZmln", Runner: &scaleset.RunnerRef{ID: 5, Name: name, ScaleSetID: scaleSetID}}, nil
}

func (f *fakeRunnerGitHub) OpenSession(context.Context, int, string) (service.RunnerSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessionOn {
		return nil, scaleset.ErrSessionConflict
	}
	f.sessionOn = true
	return &fakeRunnerSession{f: f}, nil
}

type fakeRunnerSession struct{ f *fakeRunnerGitHub }

func (s *fakeRunnerSession) Statistics() *scaleset.Statistics {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	st := s.f.opening
	return &st
}

// errScriptDone ends a session once the script is played.
var errScriptDone = errors.New("script played")

func (s *fakeRunnerSession) Next(ctx context.Context, _, maxCapacity int) (*scaleset.Message, error) {
	s.f.mu.Lock()
	if s.f.block {
		s.f.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	defer s.f.mu.Unlock()
	s.f.maxAsked = append(s.f.maxAsked, maxCapacity)
	if len(s.f.messages) == 0 {
		return nil, errScriptDone
	}
	m := s.f.messages[0]
	s.f.messages = s.f.messages[1:]
	return m, nil
}

func (s *fakeRunnerSession) AcquireJobs(_ context.Context, ids []int64) ([]int64, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.acquired = append(s.f.acquired, ids...)
	return ids, nil
}

func (s *fakeRunnerSession) Ack(_ context.Context, id int) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.acked = append(s.f.acked, id)
	return nil
}

func (s *fakeRunnerSession) Close(context.Context) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.sessionOn = false
	return nil
}

func runnerFixture(t *testing.T) (context.Context, *gorm.DB, *service.Services, *fakeRunnerGitHub, *fake.Clientset, runnerIDs) {
	t.Helper()
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	gh := &fakeRunnerGitHub{sets: map[string]int{}}
	cs := fake.NewSimpleClientset()
	service.UseRunnerAPIForTest(svcs, func(*meshdb.RunnerPool, *meshdb.GitIntegration) service.RunnerAPI { return gh }, cs)
	orgID := seedOrg(t, gdb, "acme", nil)
	require.NoError(t, svcs.Features.Set(ctx, orgID, service.FeatureRunners, true))
	app := meshdb.GitIntegration{OrganizationID: orgID, Provider: "github", AuthMethod: "app", Name: "acme-org",
		Purpose: meshdb.GitPurposeRunners, InstallationID: "123", GHAppID: "1"}
	require.NoError(t, gdb.Create(&app).Error)
	return ctx, gdb, svcs, gh, cs, runnerIDs{org: orgID, app: app.ID}
}

type runnerIDs struct{ org, app uuid.UUID }

func TestARunnerPoolNeedsAnInstalledRunnersAppAndAGoodName(t *testing.T) {
	ctx, gdb, svcs, _, _, ids := runnerFixture(t)

	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)
	assert.Equal(t, "acme-org", pool.Owner, "a pool registers runners where its App is installed")
	assert.Equal(t, 2, pool.MaxConcurrent)

	_, err = svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	assert.ErrorIs(t, err, service.ErrRunnerPoolTaken)
	for _, bad := range []string{"CI", "-ci", "ci-", "c i", strings.Repeat("a", 33)} {
		_, err = svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: bad, GitIntegrationID: ids.app})
		assert.ErrorIs(t, err, service.ErrRunnerPoolName, bad)
	}
	_, err = svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "big", GitIntegrationID: ids.app, MaxConcurrent: service.MaxRunnersPerPool + 1})
	assert.ErrorIs(t, err, service.ErrInvalidRunnerInput)
	_, err = svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "huge", GitIntegrationID: ids.app, Size: "huge"})
	assert.ErrorIs(t, err, service.ErrInvalidRunnerInput)
	assert.Equal(t, "standard", pool.Size, "runners are standard unless a pool says otherwise")

	pending := meshdb.GitIntegration{OrganizationID: ids.org, Provider: "github", AuthMethod: "app", Name: "pending", Purpose: meshdb.GitPurposeRunners}
	require.NoError(t, gdb.Create(&pending).Error)
	_, err = svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "later", GitIntegrationID: pending.ID})
	assert.ErrorIs(t, err, service.ErrRunnerAppNotReady)

	builds := meshdb.GitIntegration{OrganizationID: ids.org, Provider: "github", AuthMethod: "app", Name: "code", InstallationID: "9"}
	require.NoError(t, gdb.Create(&builds).Error)
	_, err = svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "wrong", GitIntegrationID: builds.ID})
	assert.ErrorIs(t, err, service.ErrGitIntegrationNotFound, "an App that reads code cannot run CI")
}

func TestARunnersAppIsNeverAPlaceToBuildFrom(t *testing.T) {
	ctx, _, svcs, _, _, ids := runnerFixture(t)
	list, err := svcs.GitIntegrations.List(ctx, ids.org)
	require.NoError(t, err)
	assert.Empty(t, list, "the integrations a build picks from leave out the runners App")
	apps, err := svcs.GitIntegrations.ListRunnerApps(ctx, ids.org)
	require.NoError(t, err)
	require.Len(t, apps, 1)
	assert.True(t, apps[0].Connected)
	assert.ErrorIs(t, svcs.GitIntegrations.UsableIn(ctx, ids.org, ids.app, uuid.New()), service.ErrGitIntegrationNotFound)
}

func TestTheListenerMakesTheScaleSetAndWritesEachJobOnce(t *testing.T) {
	ctx, gdb, svcs, gh, _, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app, MaxConcurrent: 4})
	require.NoError(t, err)

	queued := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	assigned := scaleset.Job{Kind: scaleset.JobAssigned, JobID: "j100", RunnerRequestID: 100, Owner: "acme-org", Repo: "api",
		JobName: "test", WorkflowRef: "acme-org/api/.github/workflows/ci.yml@refs/heads/main", WorkflowRunID: 482, Event: "push", QueueTime: queued}
	gh.messages = []*scaleset.Message{
		{ID: 1, Statistics: &scaleset.Statistics{TotalAssignedJobs: 1}, Jobs: []scaleset.Job{
			{Kind: scaleset.JobAvailable, JobID: "j100", RunnerRequestID: 100, Owner: "acme-org", Repo: "api", QueueTime: queued}, assigned}},
		{ID: 2, Statistics: &scaleset.Statistics{TotalAssignedJobs: 1, TotalRunningJobs: 1}, Jobs: []scaleset.Job{
			{Kind: scaleset.JobStarted, JobID: "j100", RunnerName: "ci-ab12cd34", RunnerAssign: queued.Add(6 * time.Second)},
			{Kind: scaleset.JobCompleted, JobID: "j100", RunnerName: "ci-ab12cd34", Result: "succeeded", FinishTime: queued.Add(3 * time.Minute)},
			// A job whose earlier messages this listener never saw.
			{Kind: scaleset.JobCompleted, JobID: "j101", Repo: "web", Result: "failed"},
		}},
		// Delivered again, as a batch not acknowledged in time is.
		{ID: 1, Jobs: []scaleset.Job{assigned}},
	}
	err = service.RunRunnerSessionForTest(ctx, svcs, pool.ID)
	require.ErrorIs(t, err, errScriptDone)

	assert.Equal(t, 1, gh.created, "the scale set is made once")
	var stored meshdb.RunnerPool
	require.NoError(t, gdb.First(&stored, "id = ?", pool.ID).Error)
	assert.Equal(t, 77, stored.ScaleSetID)
	assert.Equal(t, []int{1, 2, 1}, gh.acked, "each batch is acknowledged after it is written")
	assert.Equal(t, 4, gh.maxAsked[0], "GitHub is told the pool's maximum on every poll")
	assert.Equal(t, []int64{100}, gh.acquired, "a job GitHub offers is taken, or it stays unassigned")

	page, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{})
	require.NoError(t, err)
	jobs := page.Jobs
	require.Len(t, jobs, 2, "a job delivered twice is one row")
	byJob := map[string]meshdb.RunnerJob{}
	for _, j := range jobs {
		byJob[j.JobID] = j
	}
	done := byJob["j100"]
	assert.Equal(t, int64(100), done.RunnerRequestID, "a request id GitHub sent is kept, and its later 0s change nothing")
	assert.Equal(t, "api", done.Repo)
	assert.Equal(t, "test", done.JobName)
	assert.Equal(t, int64(482), done.WorkflowRunID)
	assert.Equal(t, "push", done.Event)
	assert.Equal(t, "ci-ab12cd34", done.RunnerName)
	assert.Equal(t, "succeeded", done.Result)
	require.NotNil(t, done.QueuedAt)
	require.NotNil(t, done.StartedAt)
	require.NotNil(t, done.FinishedAt)
	assert.WithinDuration(t, queued, *done.QueuedAt, time.Second)
	assert.WithinDuration(t, queued.Add(3*time.Minute), *done.FinishedAt, time.Second)
	assert.Equal(t, "failed", byJob["j101"].Result)
	assert.Equal(t, "web", byJob["j101"].Repo)
	assert.NotNil(t, byJob["j101"].QueuedAt, "a job GitHub sent no queue time for is queued from when the pool heard of it")

	// The next session finds the scale set rather than making another.
	gh.messages = nil
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	assert.Equal(t, 1, gh.created)
}

func TestARunnerIsStartedWithItsOwnSingleUseConfig(t *testing.T) {
	ctx, gdb, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app, Sandboxed: true})
	require.NoError(t, err)

	_, err = svcs.Runners.StartRunner(ctx, ids.org, pool.ID)
	assert.ErrorIs(t, err, service.ErrRunnerNotListening, "no runner before GitHub knows the pool")

	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	name, err := svcs.Runners.StartRunner(ctx, ids.org, pool.ID)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(name, "ci-"))
	assert.Equal(t, []string{name}, gh.jit, "the config names the runner")

	job, err := cs.BatchV1().Jobs(appk8s.RunnerNamespace).Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "Y29uZmln", job.Spec.Template.Spec.Containers[0].Env[0].Value)
	assert.Equal(t, appk8s.SandboxRuntimeClass, *job.Spec.Template.Spec.RuntimeClassName)

	view, err := svcs.Runners.GetPool(ctx, ids.org, pool.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, view.Runners, "the pool counts its runner from the cluster")

	_, err = svcs.Runners.StartRunner(ctx, seedOrg(t, gdb, "other", nil), pool.ID)
	assert.Error(t, err, "another workspace's org cannot start this pool's runners")
}

func TestDeletingAPoolRemovesItFromGitHubAndTheCluster(t *testing.T) {
	ctx, gdb, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	_, err = svcs.Runners.StartRunner(ctx, ids.org, pool.ID)
	require.NoError(t, err)

	assert.Error(t, svcs.GitIntegrations.Delete(ctx, ids.app), "an App its pools use stays")
	require.NoError(t, svcs.Runners.DeletePool(ctx, ids.org, pool.ID))
	assert.NoError(t, svcs.GitIntegrations.Delete(ctx, ids.app), "with its pools gone, the App may go")
	assert.Equal(t, []int{77}, gh.deleted)
	var n int64
	gdb.Model(&meshdb.RunnerPool{}).Where("id = ?", pool.ID).Count(&n)
	assert.Zero(t, n)
	jobs, _ := cs.BatchV1().Jobs(appk8s.RunnerNamespace).List(ctx, metav1.ListOptions{})
	assert.Empty(t, jobs.Items)
}

func runnerJobs(t *testing.T, cs *fake.Clientset) []batchv1.Job {
	t.Helper()
	list, err := cs.BatchV1().Jobs(appk8s.RunnerNamespace).List(context.Background(), metav1.ListOptions{LabelSelector: appk8s.RunnerPoolLabel})
	require.NoError(t, err)
	return list.Items
}

func TestAPoolStartsAsManyRunnersAsGitHubHasJobsUpToItsMaximum(t *testing.T) {
	ctx, _, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app, MaxConcurrent: 3})
	require.NoError(t, err)

	gh.opening = scaleset.Statistics{TotalAssignedJobs: 2}
	gh.messages = []*scaleset.Message{
		{ID: 1, Statistics: &scaleset.Statistics{TotalAssignedJobs: 2}}, // the same two: nothing new
		{ID: 2, Statistics: &scaleset.Statistics{TotalAssignedJobs: 7}}, // more than the pool's maximum
	}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)

	jobs := runnerJobs(t, cs)
	assert.Len(t, jobs, 3, "two at first, then one more to the maximum")
	assert.Len(t, gh.jit, 3, "each runner has its own config")
	for _, j := range jobs {
		assert.Equal(t, "5", j.Annotations[appk8s.RunnerIDAnnotation], "the runner's GitHub id is kept on its Job")
	}
}

func TestAPoolNeverTakesRunnersItDidNotMake(t *testing.T) {
	ctx, _, svcs, gh, _, ids := runnerFixture(t)

	// Another install's pool, or runners set up by hand, already use the name.
	gh.sets["ci"] = 55
	_, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.ErrorIs(t, err, service.ErrRunnerNameInUse, "a pool sharing them would take their jobs, and removing it would delete them")

	// Made while GitHub had no such group, then one appears that it did not make.
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "build", GitIntegrationID: ids.app})
	require.NoError(t, err)
	gh.sets["build"] = 56
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), service.ErrRunnerNameInUse)
	assert.Zero(t, gh.created, "nothing is made in its place")
}

func TestAnOpenJobShowsItsRunnerBeforeGitHubSaysItStarted(t *testing.T) {
	ctx, gdb, svcs, _, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)
	require.NoError(t, gdb.Create(&meshdb.RunnerJob{PoolID: pool.ID, JobID: "j1", Repo: "api"}).Error)
	require.NoError(t, gdb.Create(&meshdb.RunnerJob{PoolID: pool.ID, JobID: "j2", Repo: "api"}).Error)

	open := func() []meshdb.RunnerJob {
		page, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Open: true})
		require.NoError(t, err)
		return page.Jobs
	}
	jobs := open()
	assert.Empty(t, jobs[0].RunnerState, "no runner yet: it waits")

	pod := func(name string, at time.Time, running bool) {
		p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-x", Namespace: appk8s.RunnerNamespace, CreationTimestamp: metav1.NewTime(at),
			Labels: map[string]string{appk8s.RunnerPoolLabel: pool.ID.String(), appk8s.RunnerNameLabel: name}},
			Spec: corev1.PodSpec{NodeName: "gateway"}, Status: corev1.PodStatus{Phase: corev1.PodPending}}
		if running {
			p.Status.Phase = corev1.PodRunning
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "runner", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
		}
		_, err := cs.CoreV1().Pods(appk8s.RunnerNamespace).Create(ctx, &p, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	now := time.Now()
	pod("ci-a", now.Add(-time.Minute), true)
	pod("ci-b", now, false)
	jobs = open()
	assert.Equal(t, "running", jobs[0].RunnerState, "GitHub tells a short job's start only with its end; the cluster says it sooner")
	assert.Equal(t, "gateway", jobs[0].NodeName)
	assert.Equal(t, "starting", jobs[1].RunnerState)
}

func TestStoppingTheAPIClosesEachPoolsSession(t *testing.T) {
	ctx, _, svcs, gh, _, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)

	gh.block = true
	service.StartRunnerListenerForTest(svcs, *pool)
	require.Eventually(t, func() bool {
		gh.mu.Lock()
		defer gh.mu.Unlock()
		return gh.sessionOn
	}, 5*time.Second, 20*time.Millisecond, "the listener holds a session")

	svcs.Runners.Stop(5 * time.Second)
	gh.mu.Lock()
	defer gh.mu.Unlock()
	assert.False(t, gh.sessionOn, "the session is closed before the API exits, so the next one can listen at once")
}

func TestARunnerThatFinishedIsRemovedAtOnce(t *testing.T) {
	ctx, _, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)

	gh.opening = scaleset.Statistics{TotalAssignedJobs: 1}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	jobs := runnerJobs(t, cs)
	require.Len(t, jobs, 1)
	done := jobs[0]
	done.Status.Succeeded = 1
	_, err = cs.BatchV1().Jobs(appk8s.RunnerNamespace).UpdateStatus(ctx, &done, metav1.UpdateOptions{})
	require.NoError(t, err)

	gh.opening = scaleset.Statistics{}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	assert.Empty(t, runnerJobs(t, cs), "a runner whose job is done goes with what the job wrote")
	assert.Empty(t, gh.removed, "it left GitHub by itself")
}

func TestARunnerThatFailedHoldsBackNewOnesAndSaysWhy(t *testing.T) {
	ctx, gdb, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)

	gh.opening = scaleset.Statistics{TotalAssignedJobs: 1}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	jobs := runnerJobs(t, cs)
	require.Len(t, jobs, 1)
	failed := jobs[0]
	failed.Status.Failed = 1
	_, err = cs.BatchV1().Jobs(appk8s.RunnerNamespace).UpdateStatus(ctx, &failed, metav1.UpdateOptions{})
	require.NoError(t, err)

	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	assert.Len(t, runnerJobs(t, cs), 1, "no new runner while one just failed")
	var stored meshdb.RunnerPool
	require.NoError(t, gdb.First(&stored, "id = ?", pool.ID).Error)
	assert.Contains(t, stored.LastError, "failed to start")
}

func TestARunnerThatNeverGotAJobIsRemovedFromTheClusterAndGitHub(t *testing.T) {
	ctx, _, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)
	gh.opening = scaleset.Statistics{TotalAssignedJobs: 1}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	jobs := runnerJobs(t, cs)
	require.Len(t, jobs, 1)

	// It has waited longer than a runner may, and GitHub no longer has a job.
	old := jobs[0]
	old.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
	_, err = cs.BatchV1().Jobs(appk8s.RunnerNamespace).Update(ctx, &old, metav1.UpdateOptions{})
	require.NoError(t, err)
	gh.opening = scaleset.Statistics{}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)

	assert.Empty(t, runnerJobs(t, cs))
	assert.Equal(t, []int64{5}, gh.removed)
}

func TestAPoolsRunnersGoOnlyToTheMachinesChosenAndTheChoiceCanChange(t *testing.T) {
	ctx, _, svcs, _, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app,
		Nodes: []string{"worker-1", " gateway", "worker-1", ""}})
	require.NoError(t, err)
	assert.Equal(t, []string{"worker-1", "gateway"}, pool.Nodes, "blank and repeated names are dropped")

	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	name, err := svcs.Runners.StartRunner(ctx, ids.org, pool.ID)
	require.NoError(t, err)
	job, err := cs.BatchV1().Jobs(appk8s.RunnerNamespace).Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, err)
	spec := job.Spec.Template.Spec
	assert.Empty(t, spec.NodeName, "the scheduler still chooses, by room, among the machines")
	assert.Empty(t, spec.NodeSelector, "chosen machines may be any in the cluster, not only those that build")
	terms := spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	require.Len(t, terms, 1)
	assert.Equal(t, []string{"worker-1", "gateway"}, terms[0].MatchExpressions[0].Values)

	none := []string{}
	four := 4
	updated, err := svcs.Runners.UpdatePool(ctx, ids.org, pool.ID, service.RunnerPoolUpdate{Nodes: &none, MaxConcurrent: &four})
	require.NoError(t, err)
	assert.Empty(t, updated.Nodes, "no machines chosen is any that runs workloads")
	assert.Equal(t, 4, updated.MaxConcurrent)
	tooMany := service.MaxRunnersPerPool + 1
	_, err = svcs.Runners.UpdatePool(ctx, ids.org, pool.ID, service.RunnerPoolUpdate{MaxConcurrent: &tooMany})
	assert.ErrorIs(t, err, service.ErrInvalidRunnerInput)

	// A pod placed on a machine is counted there.
	_, err = cs.CoreV1().Pods(appk8s.RunnerNamespace).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-x", Labels: map[string]string{appk8s.RunnerPoolLabel: pool.ID.String(), appk8s.RunnerNameLabel: name}},
		Spec:       corev1.PodSpec{NodeName: "worker-1"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	view, err := svcs.Runners.GetPool(ctx, ids.org, pool.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"worker-1": 1}, view.Placement)
}

func TestAPoolsHistoryIsReadAPageAtATimeFilteredAndCountedInTheDatabase(t *testing.T) {
	ctx, gdb, svcs, _, _, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)

	now := time.Now()
	at := func(min int) *time.Time { t := now.Add(-time.Duration(min) * time.Minute); return &t }
	// 120 finished jobs, one a minute, across two repositories and machines;
	// every tenth failed; plus one still running and one from two months ago.
	for i := 0; i < 120; i++ {
		repo, node, result := "api", "gateway", "succeeded"
		if i%2 == 1 {
			repo, node = "web", "worker-1"
		}
		if i%10 == 0 {
			result = "failed"
		}
		require.NoError(t, gdb.Create(&meshdb.RunnerJob{PoolID: pool.ID, RunnerRequestID: int64(1000 + i), Owner: "acme-org", Repo: repo,
			JobName: "test", NodeName: node, Result: result, QueuedAt: at(i + 2), StartedAt: at(i + 1), FinishedAt: at(i)}).Error)
	}
	require.NoError(t, gdb.Create(&meshdb.RunnerJob{PoolID: pool.ID, RunnerRequestID: 1, Repo: "api", StartedAt: at(1)}).Error)
	require.NoError(t, gdb.Create(&meshdb.RunnerJob{PoolID: pool.ID, RunnerRequestID: 2, Repo: "api", Result: "succeeded",
		QueuedAt: at(90 * 24 * 60), StartedAt: at(90 * 24 * 60), FinishedAt: at(60 * 24 * 60)}).Error)

	first, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{})
	require.NoError(t, err)
	require.Len(t, first.Jobs, 50, "the first page is 50")
	assert.Equal(t, int64(1000), first.Jobs[0].RunnerRequestID, "newest finished first")
	require.NotEmpty(t, first.Next)

	seen := map[int64]bool{}
	for _, j := range first.Jobs {
		seen[j.RunnerRequestID] = true
	}
	next := first.Next
	for next != "" {
		page, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Before: next})
		require.NoError(t, err)
		for _, j := range page.Jobs {
			assert.False(t, seen[j.RunnerRequestID], "no job on two pages")
			seen[j.RunnerRequestID] = true
		}
		next = page.Next
	}
	assert.Len(t, seen, 121, "every finished job, the old one too, once; the open one is not history")

	web, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Repo: "acme-org/web", Node: "worker-1", Limit: 200})
	require.NoError(t, err)
	assert.Len(t, web.Jobs, 60, "filters search the whole history, not a page")
	failed, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Result: "failed", Limit: 200})
	require.NoError(t, err)
	assert.Len(t, failed.Jobs, 12)

	fresh, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{After: first.Jobs[2].FinishedAt})
	require.NoError(t, err)
	assert.Len(t, fresh.Jobs, 2, "only what finished after the newest one shown")

	open, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Open: true})
	require.NoError(t, err)
	require.Len(t, open.Jobs, 1)

	_, err = svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Before: "nonsense"})
	assert.ErrorIs(t, err, service.ErrRunnerCursor)

	sum, err := svcs.Runners.Summary(ctx, ids.org, pool.ID)
	require.NoError(t, err)
	assert.Equal(t, 120, sum.Jobs, "the last 24 hours, counted whole")
	assert.Equal(t, 12, sum.Failed)
	require.NotNil(t, sum.MedianRun)
	assert.InDelta(t, 60, *sum.MedianRun, 1)
	assert.InDelta(t, 120, sum.RunMinutes, 1)
	assert.Equal(t, []string{"/api", "acme-org/api", "acme-org/web"}, sum.Repos)
	assert.Equal(t, []string{"failed", "succeeded"}, sum.Results)
	assert.Equal(t, []string{"gateway", "worker-1"}, sum.Nodes)
	assert.Equal(t, map[string]int{"gateway": 60, "worker-1": 60}, sum.ByNode)

	service.PruneRunnerJobsForTest(ctx, svcs)
	all, err := svcs.Runners.ListJobs(ctx, ids.org, pool.ID, service.RunnerJobQuery{Limit: 200})
	require.NoError(t, err)
	assert.Len(t, all.Jobs, 120, "a job finished more than 30 days ago is gone")
}
