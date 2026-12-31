package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/server"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/scaleset"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func reportK3s(t *testing.T, hostDir, name string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(hostagent.StateDir(hostDir), name), b, 0o644))
}

func runningK3s() hostagent.K3sRun {
	return hostagent.K3sRun{ID: "1", State: "running", Step: "Updating box", From: "v1.37.3+k3s1", To: "v1.37.4+k3s1", HeartbeatAt: time.Now().UTC().Format(time.RFC3339)}
}

func TestOnlyTheServersOwnerUpgradesK3s(t *testing.T) {
	ctx := context.Background()
	e, svc, hostDir := newMigrationEnv(t, true)
	reportK3s(t, hostDir, hostagent.K3sFile, hostagent.K3sReport{Current: "v1.37.3+k3s1", Next: "v1.37.4+k3s1", Machines: []hostagent.K3sMachine{{Name: "box"}}, Error: "dial box"})
	admin := upgradeUser(t, e.db, "admin", meshdb.UserHuman)
	upgradeMember(t, e.db, e.first, admin, meshdb.RoleAdmin)

	_, err := svc.System.RequestK3sUpgrade(ctx, admin, "v1.37.4+k3s1")
	require.ErrorIs(t, err, service.ErrNotInstanceOwner)
	_, err = svc.System.SetK3sSettings(ctx, admin, hostagent.K3sSettings{Auto: true})
	require.ErrorIs(t, err, service.ErrNotInstanceOwner)
	st, err := svc.System.GetK3s(ctx, admin, "")
	require.NoError(t, err)
	assert.Equal(t, "v1.37.4+k3s1", st.Report.Next)
	assert.Empty(t, st.Report.Machines, "the machines are the owner's to see")
	assert.NotEmpty(t, st.Report.Error, "a list that cannot be read is not one without a newer release")
	assert.NotContains(t, st.Report.Error, "box")
	catchUp := runningK3s()
	catchUp.CatchUp = &hostagent.K3sCatchUp{Machine: "box"}
	reportK3s(t, hostDir, hostagent.K3sRunFile, catchUp)
	st, err = svc.System.GetK3s(ctx, admin, "")
	require.NoError(t, err)
	assert.Equal(t, &hostagent.K3sCatchUp{}, st.Run.CatchUp, "one machine moves, not the cluster")
	require.NoError(t, os.Remove(filepath.Join(hostagent.StateDir(hostDir), hostagent.K3sRunFile)))

	id, err := svc.System.RequestK3sUpgrade(ctx, e.owner, "v1.37.4+k3s1")
	require.NoError(t, err)
	req, err := hostagent.ReadRequestFile(filepath.Join(hostagent.InboxDir(hostDir), hostagent.RequestClusterUpgrade+"-"+id+".json"))
	require.NoError(t, err)
	assert.Equal(t, "v1.37.4+k3s1", req.Args["release"], "the host agent moves to what was shown, or not at all")
	_, err = svc.System.RequestK3sUpgrade(ctx, e.owner, "v1.37.4+k3s1")
	require.ErrorIs(t, err, service.ErrK3sUpgradeRunning, "already asked")

	require.NoError(t, os.Remove(filepath.Join(hostagent.InboxDir(hostDir), hostagent.RequestFileName(req))))
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	_, err = svc.System.RequestK3sUpgrade(ctx, e.owner, "v1.37.4+k3s1")
	require.ErrorIs(t, err, service.ErrK3sUpgradeRunning)
}

func TestAnUpgradeOfK3sNeedsAHostAgentThatReports(t *testing.T) {
	e, svc, _ := newMigrationEnv(t, false)
	_, err := svc.System.RequestK3sUpgrade(context.Background(), e.owner, "v1.37.4+k3s1")
	require.ErrorIs(t, err, service.ErrHostAgentNotReporting)
}

func TestADeploymentWaitsForTheUpgradeOfK3s(t *testing.T) {
	_, svc, hostDir := newMigrationEnv(t, true)
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	client := fake.NewSimpleClientset()
	service.UseK8sForTest(svc, client)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }()
		service.RunPipelineForTest(ctx, svc, "shop")
	}()
	time.Sleep(300 * time.Millisecond)
	assert.Empty(t, client.Actions(), "nothing reached the cluster")

	over := runningK3s()
	over.State = "succeeded"
	reportK3s(t, hostDir, hostagent.K3sRunFile, over)
	require.Eventually(t, func() bool {
		_, err := client.CoreV1().Namespaces().Get(ctx, "shop", metav1.GetOptions{})
		return err == nil
	}, 10*time.Second, 50*time.Millisecond, "it goes on once the upgrade is over")
	cancel()
	<-done
}

func TestARunnerWaitsForTheUpgradeOfK3s(t *testing.T) {
	ctx, _, svcs, gh, cs, ids := runnerFixture(t)
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app, MaxConcurrent: 3})
	require.NoError(t, err)
	service.HoldRunnersForTest(svcs, runningK3s())
	gh.opening = scaleset.Statistics{TotalAssignedJobs: 2}
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	assert.Empty(t, runnerJobs(t, cs))

	service.HoldRunnersForTest(svcs, hostagent.K3sRun{State: "succeeded"})
	require.ErrorIs(t, service.RunRunnerSessionForTest(ctx, svcs, pool.ID), errScriptDone)
	assert.Len(t, runnerJobs(t, cs), 2, "GitHub still has them")
}

// Only what ends while the API runs is told: a restart says nothing again.
func TestTheEndOfAnUpgradeOfK3sIsToldOnce(t *testing.T) {
	e, svc, hostDir := newMigrationEnv(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := svc.Notifications.Create(ctx, e.first, service.CreateNotificationInput{
		Name: "hook", Type: meshdb.NotificationWebhook,
		Config: map[string]string{"url": "http://127.0.0.1:1"}, Events: []string{"cluster.upgraded", "cluster.upgrade_failed"},
	})
	require.NoError(t, err)
	told := func() (events []string) {
		require.NoError(t, e.db.Model(&meshdb.NotificationDelivery{}).Order("created_at").Pluck("event", &events).Error)
		return events
	}
	done := runningK3s()
	done.State = "succeeded"
	reportK3s(t, hostDir, hostagent.K3sRunFile, done)
	service.FollowK3sForTest(ctx, svc, 20*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Empty(t, told(), "it ended before the API started")

	failed := runningK3s()
	failed.ID, failed.State, failed.Error, failed.RolledBack = "2", "failed", "box: not ready", true
	reportK3s(t, hostDir, hostagent.K3sRunFile, failed)
	require.Eventually(t, func() bool { return len(told()) == 1 }, 5*time.Second, 20*time.Millisecond)
	done.ID, done.Reboot = "3", map[string]string{"box": "1"}
	reportK3s(t, hostDir, hostagent.K3sRunFile, done)
	require.Eventually(t, func() bool { return len(told()) == 2 }, 5*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"cluster.upgrade_failed", "cluster.upgraded"}, told())

	// A machine catching up is not another upgrade.
	again := done
	again.State, again.CatchUp = "running", &hostagent.K3sCatchUp{Machine: "late", State: "succeeded"}
	reportK3s(t, hostDir, hostagent.K3sRunFile, again)
	time.Sleep(100 * time.Millisecond)
	reportK3s(t, hostDir, hostagent.K3sRunFile, done)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, told(), 2)

	// Nor is a patch that did not start, told once however long it lasts.
	for _, why := range []string{"Not enough disk on box.", "The server is not ready."} {
		reportK3s(t, hostDir, hostagent.K3sFile, hostagent.K3sReport{Current: "v1.37.4+k3s1", NightBlocked: why})
		time.Sleep(100 * time.Millisecond)
	}
	require.Len(t, told(), 3)

	var sent []meshdb.NotificationDelivery
	require.NoError(t, e.db.Find(&sent).Error)
	assert.Contains(t, fmt.Sprint(sent), "Machines to restart to finish: 1")
	for _, d := range sent {
		assert.NotContains(t, fmt.Sprint(d.Data), "box", "what failed is the owner's to read")
	}
}

// The server lost its power during an upgrade: it went back before the API was
// there to see it.
func TestAnUpgradeThatEndedWhileTheAPIWasDownIsTold(t *testing.T) {
	e, svc, hostDir := newMigrationEnv(t, true)
	ctx := context.Background()
	_, err := svc.Notifications.Create(ctx, e.first, service.CreateNotificationInput{
		Name: "hook", Type: meshdb.NotificationWebhook,
		Config: map[string]string{"url": "http://127.0.0.1:1"}, Events: []string{"cluster.upgrade_failed"},
	})
	require.NoError(t, err)
	told := func() (n int64) {
		require.NoError(t, e.db.Model(&meshdb.NotificationDelivery{}).Count(&n).Error)
		return n
	}
	at := func(ago time.Duration) string { return time.Now().Add(-ago).UTC().Format(time.RFC3339) }
	failed := runningK3s()
	failed.State, failed.Error, failed.RolledBack = "failed", "the upgrade was interrupted", true
	restart := func() {
		service.New(e.db, &config.Config{UpgradeDir: e.dir, HostDir: hostDir})
		time.Sleep(300 * time.Millisecond)
	}
	failed.StartedAt, failed.FinishedAt = at(30*time.Hour), at(29*time.Hour)
	reportK3s(t, hostDir, hostagent.K3sRunFile, failed)
	restart()
	assert.Zero(t, told(), "too old to be news")

	failed.StartedAt, failed.FinishedAt = at(10*time.Minute), at(5*time.Minute)
	reportK3s(t, hostDir, hostagent.K3sRunFile, failed)
	restart()
	assert.EqualValues(t, 1, told())
	restart()
	assert.EqualValues(t, 1, told(), "once")
}

func TestABackupAndAnUpgradeOfK3sKeepOutOfEachOthersWay(t *testing.T) {
	e, svc, hostDir := newMigrationEnv(t, true)
	host, ctx := hostagent.Local(hostDir), context.Background()
	flag := filepath.Join(hostDir, hostagent.BackupFile)
	for name, work := range service.BackupWorkForTest(svc) {
		_ = os.Remove(flag)
		work(ctx)
		assert.FileExists(t, flag, "a %s tells the host agent", name)
		assert.False(t, hostagent.BackupRunning(host, time.Now()), "a %s says it is over", name)
	}

	storage := meshdb.StorageIntegration{OrganizationID: e.first, Name: "s", Endpoint: "127.0.0.1:1", Bucket: "b"}
	require.NoError(t, e.db.Create(&storage).Error)
	require.NoError(t, e.db.Create(&meshdb.SystemBackupConfig{Base: meshdb.Base{CreatedAt: time.Now().Add(-time.Hour)},
		OrganizationID: e.first, StorageIntegrationID: storage.ID, Enabled: true, Schedule: "* * * * *"}).Error)
	_ = os.Remove(flag)
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	time.Sleep(2100 * time.Millisecond) // the last look at the upgrade stands for two seconds
	service.BackupTickForTest(ctx, svc)
	time.Sleep(200 * time.Millisecond)
	assert.NoFileExists(t, flag, "nothing starts during an upgrade")
	over := runningK3s()
	over.State = "succeeded"
	reportK3s(t, hostDir, hostagent.K3sRunFile, over)
	require.Eventually(t, func() bool {
		service.BackupTickForTest(ctx, svc)
		time.Sleep(500 * time.Millisecond) // one that started shows, and is not started twice
		_, err := os.Stat(flag)
		return err == nil
	}, 10*time.Second, 100*time.Millisecond, "still due")
	require.Eventually(t, func() bool { return !hostagent.BackupRunning(host, time.Now()) }, 30*time.Second, 50*time.Millisecond, "over before its folder goes")
}

// The whole API, as it is served: a machine joining is a change that needs no
// session.
func TestTheAPIRefusesChangesDuringAnUpgradeOfK3s(t *testing.T) {
	e, _, hostDir := newMigrationEnv(t, true)
	api := server.New(&config.Config{UpgradeDir: e.dir, HostDir: hostDir, JWTSecret: "s"}, e.db).Handler
	join := func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/v1/nodes/self-register", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		api.ServeHTTP(w, r)
		return w.Code
	}
	health := httptest.NewRecorder()
	api.ServeHTTP(health, httptest.NewRequest("GET", "/health", nil))
	assert.Contains(t, health.Body.String(), `"holds_for_k3s":true`, "the CLI starts no upgrade without it")
	assert.NotEqual(t, http.StatusServiceUnavailable, join())
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	assert.Eventually(t, func() bool { return join() == http.StatusServiceUnavailable }, 10*time.Second, 100*time.Millisecond)
}

func TestPreviewsWaitForTheUpgradeOfK3s(t *testing.T) {
	_, _, hostDir := newMigrationEnv(t, true)
	w := newPreviewWorld(t)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.prod})
	svcs := service.New(w.db, &config.Config{HostDir: hostDir})
	service.UseK8sForTest(svcs, fake.NewSimpleClientset())
	var asked atomic.Int32
	service.UsePullsForTest(svcs, func(string) ([]service.PullRequest, error) { asked.Add(1); return nil, nil })
	var git meshdb.GitIntegration
	require.NoError(t, w.db.First(&git).Error)
	for name, sync := range map[string]func(){
		"asked for": func() { svcs.Previews.SyncSoon(w.prod) },
		"a webhook": func() { svcs.Previews.OnRepoEvent(git.ID, "acme/shop", false) },
	} {
		run := runningK3s()
		reportK3s(t, hostDir, hostagent.K3sRunFile, run)
		time.Sleep(2100 * time.Millisecond) // the last look at the upgrade stands for two seconds
		asked.Store(0)
		sync()
		time.Sleep(300 * time.Millisecond)
		assert.Zero(t, asked.Load(), name)
		run.State = "succeeded"
		reportK3s(t, hostDir, hostagent.K3sRunFile, run)
		assert.Eventually(t, func() bool { return asked.Load() > 0 }, 10*time.Second, 50*time.Millisecond, name)
	}
}

// Two deployments of a service asked for during an upgrade: only the newest
// goes on, and an API that restarted meanwhile still deploys it.
func TestOnlyTheNewestHeldDeploymentGoesOn(t *testing.T) {
	e, svc, hostDir := newMigrationEnv(t, true)
	ctx := context.Background()
	project := meshdb.Project{OrganizationID: e.first, Name: "shop", Slug: "shop"}
	require.NoError(t, e.db.Create(&project).Error)
	web := meshdb.Service{ProjectID: project.ID, Name: "web", Slug: "web", Type: meshdb.ServiceTypeApplication, Image: "nginx:1"}
	require.NoError(t, e.db.Create(&web).Error)
	read := func(d *meshdb.Deployment) meshdb.Deployment {
		var got meshdb.Deployment
		require.NoError(t, e.db.First(&got, "id = ?", d.ID).Error)
		return got
	}
	failed := func(d *meshdb.Deployment) func() bool {
		return func() bool { return read(d).Status == meshdb.DeploymentFailed }
	}

	run := runningK3s()
	run.StartedAt = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	reportK3s(t, hostDir, hostagent.K3sRunFile, run)
	client := fake.NewSimpleClientset()
	service.UseK8sForTest(svc, client)
	older, err := svc.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: web.ID})
	require.NoError(t, err)
	newer, err := svc.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: web.ID})
	require.NoError(t, err)
	time.Sleep(300 * time.Millisecond)
	assert.Empty(t, client.Actions(), "nothing reached the cluster")
	assert.Contains(t, read(newer).Log, "Waiting for the upgrade of k3s")
	svc.Deployments.ResumeInFlight(ctx)
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, meshdb.DeploymentDeploying, read(newer).Status, "it goes on by itself")

	restarted := service.New(e.db, &config.Config{HostDir: hostDir})
	service.UseK8sForTest(restarted, client)
	restarted.Deployments.ResumeInFlight(ctx)
	require.Eventually(t, failed(newer), 10*time.Second, 50*time.Millisecond)
	assert.Contains(t, read(newer).Log, "another deployment takes its place")
	require.Eventually(t, failed(older), 10*time.Second, 50*time.Millisecond)
	assert.Contains(t, read(older).Log, "a newer deployment waited")
	var last []meshdb.Deployment
	require.NoError(t, e.db.Where("status <> ?", meshdb.DeploymentFailed).Find(&last).Error)
	require.Len(t, last, 1)

	run.State, run.FinishedAt = "succeeded", time.Now().UTC().Format(time.RFC3339)
	reportK3s(t, hostDir, hostagent.K3sRunFile, run)
	require.Eventually(t, func() bool {
		_, err := client.AppsV1().Deployments("shop").Get(ctx, "web", metav1.GetOptions{})
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
}

// What names an image is never replaced by the branch's newest.
func TestAHeldRollbackIsNotReplacedByTheNewestCode(t *testing.T) {
	e, _, hostDir := newMigrationEnv(t, true)
	ctx := context.Background()
	project := meshdb.Project{OrganizationID: e.first, Name: "shop", Slug: "shop"}
	require.NoError(t, e.db.Create(&project).Error)
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	for name, d := range map[string]meshdb.Deployment{
		"rollback":      {Status: meshdb.DeploymentDeploying, Image: "registry/web:old", Source: meshdb.DeploySourceBuild},
		"another-image": {Status: meshdb.DeploymentDeploying, Image: "nginx:0", Source: meshdb.DeploySourceImage},
	} {
		svc := meshdb.Service{ProjectID: project.ID, Name: name, Slug: name, Type: meshdb.ServiceTypeApplication, Image: "nginx:1"}
		require.NoError(t, e.db.Create(&svc).Error)
		d.ServiceID, d.Log = svc.ID, held
		require.NoError(t, e.db.Create(&d).Error)
	}
	restarted := service.New(e.db, &config.Config{HostDir: hostDir})
	service.UseK8sForTest(restarted, fake.NewSimpleClientset())
	restarted.Deployments.ResumeInFlight(ctx)
	count := func(where string) (n int64) {
		require.NoError(t, e.db.Model(&meshdb.Deployment{}).Where(where).Count(&n).Error)
		return n
	}
	require.Eventually(t, func() bool { return count("status = 'failed'") == 2 }, 10*time.Second, 50*time.Millisecond)
	assert.EqualValues(t, 2, count("true"), "none is deployed in another's place")
	assert.EqualValues(t, 2, count("log LIKE '%Deploy it again%'"))
}

// A build pinned to a commit starts anew on that commit, not on the newest.
func TestAHeldPinnedBuildStartsAnewOnItsCommit(t *testing.T) {
	e, _, hostDir := newMigrationEnv(t, true)
	svc := heldService(t, e, "pinned")
	registry := meshdb.RegistryIntegration{OrganizationID: e.first, Name: "r", Endpoint: "registry:5000"}
	require.NoError(t, e.db.Create(&registry).Error)
	require.NoError(t, e.db.Create(&meshdb.BuildConfig{ServiceID: svc.ID, GitRepo: "https://example.com/r.git", Branch: "main", RegistryIntegrationID: &registry.ID}).Error)
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	d := meshdb.Deployment{ServiceID: svc.ID, Status: meshdb.DeploymentPending, BuildJobName: "build-gone", Source: meshdb.DeploySourceBuild, SourceCommit: "abc1234", Log: held}
	require.NoError(t, e.db.Create(&d).Error)
	restarted := service.New(e.db, &config.Config{HostDir: hostDir})
	service.UseK8sForTest(restarted, fake.NewSimpleClientset())
	restarted.Deployments.ResumeInFlight(context.Background())
	var by meshdb.Deployment
	require.Eventually(t, func() bool {
		return e.db.Where("service_id = ? AND id <> ?", svc.ID, d.ID).First(&by).Error == nil
	}, 10*time.Second, 50*time.Millisecond)
	assert.Equal(t, "abc1234", by.SourceCommit)
}

// held is the log of a deployment an upgrade of k3s holds back.
const held = "Triggered\nWaiting for the upgrade of k3s to end.\n"

func heldService(t *testing.T, e upgradeEnv, name string) meshdb.Service {
	t.Helper()
	project := meshdb.Project{OrganizationID: e.first, Name: name, Slug: name}
	require.NoError(t, e.db.Create(&project).Error)
	svc := meshdb.Service{ProjectID: project.ID, Name: "web", Slug: "web", Type: meshdb.ServiceTypeApplication, Image: "nginx:1"}
	require.NoError(t, e.db.Create(&svc).Error)
	return svc
}

// Without a restart too, only the newest goes on: an image, then a build.
func TestTheOlderHeldDeploymentIsReplaced(t *testing.T) {
	e, svc, hostDir := newMigrationEnv(t, true)
	ctx := context.Background()
	service.UseK8sForTest(svc, fake.NewSimpleClientset())
	image, build := heldService(t, e, "image"), heldService(t, e, "build")
	registry := meshdb.RegistryIntegration{OrganizationID: e.first, Name: "r", Endpoint: "registry:5000"}
	require.NoError(t, e.db.Create(&registry).Error)
	require.NoError(t, e.db.Create(&meshdb.BuildConfig{ServiceID: build.ID, GitRepo: "https://example.com/r.git", Branch: "main", RegistryIntegrationID: &registry.ID}).Error)
	run := runningK3s()
	reportK3s(t, hostDir, hostagent.K3sRunFile, run)
	var older, newer []*meshdb.Deployment
	for _, s := range []meshdb.Service{image, build} {
		for _, list := range []*[]*meshdb.Deployment{&older, &newer} {
			d, err := svc.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: s.ID})
			require.NoError(t, err)
			*list = append(*list, d)
		}
	}
	log := func(d *meshdb.Deployment) string {
		var got meshdb.Deployment
		require.NoError(t, e.db.First(&got, "id = ?", d.ID).Error)
		return got.Log
	}
	for _, d := range append(older, newer...) {
		require.Eventually(t, func() bool { return strings.Contains(log(d), "Waiting for the upgrade of k3s") }, 5*time.Second, 20*time.Millisecond)
	}
	run.State = "succeeded"
	reportK3s(t, hostDir, hostagent.K3sRunFile, run)
	for i := range older {
		require.Eventually(t, func() bool { return strings.Contains(log(older[i]), "a newer deployment waited") }, 10*time.Second, 50*time.Millisecond)
		require.Eventually(t, func() bool { return !strings.Contains(log(newer[i]), "Waiting for the upgrade of k3s") }, 10*time.Second, 50*time.Millisecond)
		assert.NotContains(t, log(newer[i]), "a newer deployment waited")
	}
}

// After a restart, what waited starts anew, even when the cluster runs an image
// of that name already; what did not wait is not taken for it.
func TestOnlyWhatWaitedStartsAnewAfterARestart(t *testing.T) {
	e, _, hostDir := newMigrationEnv(t, true)
	run := runningK3s()
	run.State, run.StartedAt, run.FinishedAt = "succeeded", time.Now().Add(-3*time.Hour).UTC().Format(time.RFC3339), time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	reportK3s(t, hostDir, hostagent.K3sRunFile, run)
	same, build, other := heldService(t, e, "same"), heldService(t, e, "build"), heldService(t, e, "other")
	client := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "same"},
		Spec:       appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx:1"}}}}},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
	})
	want := map[*meshdb.Deployment]string{
		{ServiceID: same.ID, Status: meshdb.DeploymentDeploying, Source: meshdb.DeploySourceImage, Image: "nginx:1", Log: held}:           "another deployment takes its place",
		{ServiceID: build.ID, Status: meshdb.DeploymentPending, Source: meshdb.DeploySourceBuild, BuildJobName: "build-gone", Log: held}:  "another deployment takes its place",
		{ServiceID: other.ID, Status: meshdb.DeploymentDeploying, Source: meshdb.DeploySourceImage, Image: "nginx:1", Log: "Triggered\n"}: "it had not reached the cluster yet",
	}
	for d := range want {
		require.NoError(t, e.db.Create(d).Error)
	}
	restarted := service.New(e.db, &config.Config{HostDir: hostDir})
	service.UseK8sForTest(restarted, client)
	restarted.Deployments.ResumeInFlight(context.Background())
	for d, why := range want {
		var got meshdb.Deployment
		require.Eventually(t, func() bool {
			require.NoError(t, e.db.First(&got, "id = ?", d.ID).Error)
			return got.Status == meshdb.DeploymentFailed
		}, 10*time.Second, 50*time.Millisecond)
		assert.Contains(t, got.Log, why)
		assert.NotContains(t, got.Log, "Waiting for the upgrade of k3s")
	}
}

// A long backup stays known to the host agent, which forgets one that is not
// told again.
func TestABackupUnderWayIsToldAgain(t *testing.T) {
	_, svc, hostDir := newMigrationEnv(t, true)
	service.BackupBeatForTest(t, 20*time.Millisecond)
	flag := filepath.Join(hostDir, hostagent.BackupFile)
	done := svc.K3s.BackingUp()
	require.NoError(t, os.Remove(flag))
	require.Eventually(t, func() bool { return hostagent.BackupRunning(hostagent.Local(hostDir), time.Now()) }, 5*time.Second, 10*time.Millisecond)
	done()
	time.Sleep(100 * time.Millisecond)
	assert.False(t, hostagent.BackupRunning(hostagent.Local(hostDir), time.Now()))
}

// The API restarted while a stack's first service waited: the rollout goes on
// with what takes its place.
func TestAStackFollowsWhatTakesTheHeldDeploymentsPlace(t *testing.T) {
	e, _, hostDir := newMigrationEnv(t, true)
	ctx := context.Background()
	reportK3s(t, hostDir, hostagent.K3sRunFile, runningK3s())
	web := heldService(t, e, "stacked")
	old := meshdb.Deployment{ServiceID: web.ID, Status: meshdb.DeploymentDeploying, Source: meshdb.DeploySourceImage, Image: "nginx:1", Log: held}
	require.NoError(t, e.db.Create(&old).Error)
	// A push came after it, and waits too.
	newer := meshdb.Deployment{ServiceID: web.ID, Status: meshdb.DeploymentDeploying, Source: meshdb.DeploySourceImage, Image: "nginx:1", Log: held}
	require.NoError(t, e.db.Create(&newer).Error)
	run := rollingOut(t, e, web, old.ID)

	restarted := service.New(e.db, &config.Config{HostDir: hostDir})
	service.UseK8sForTest(restarted, fake.NewSimpleClientset())
	restarted.Deployments.ResumeInFlight(ctx)
	var by meshdb.Deployment
	require.NoError(t, e.db.First(&by, "service_id = ? AND status <> ?", web.ID, meshdb.DeploymentFailed).Error)
	restarted.Stacks.ResumeRuns(ctx)
	time.Sleep(300 * time.Millisecond)
	view, err := restarted.Stacks.GetRun(ctx, run.StackID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, meshdb.StackRunRunning, view.Status)
	require.Len(t, view.Rollout, 1)
	assert.Equal(t, by.ID, *view.Rollout[0].DeploymentID)
}

// rollingOut is a stack's run that started web with that deployment.
func rollingOut(t *testing.T, e upgradeEnv, web meshdb.Service, deployment uuid.UUID) meshdb.StackRun {
	t.Helper()
	stack := meshdb.Stack{ProjectID: web.ProjectID, Name: "s"}
	require.NoError(t, e.db.Create(&stack).Error)
	steps, err := json.Marshal([]service.RolloutStep{{Name: "web", ServiceID: web.ID, DeploymentID: &deployment, Status: service.RolloutStarted}})
	require.NoError(t, err)
	run := meshdb.StackRun{StackID: stack.ID, Kind: "apply", Status: meshdb.StackRunRunning, Rollout: string(steps)}
	require.NoError(t, e.db.Create(&run).Error)
	return run
}

// Without a restart, the rollout under way follows the newer one as well.
func TestAStackFollowsTheNewerDeploymentThatWaitedToo(t *testing.T) {
	e, svc, hostDir := newMigrationEnv(t, true)
	ctx := context.Background()
	service.UseK8sForTest(svc, fake.NewSimpleClientset())
	upgrade := runningK3s()
	reportK3s(t, hostDir, hostagent.K3sRunFile, upgrade)
	web := heldService(t, e, "live")
	older, err := svc.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: web.ID})
	require.NoError(t, err)
	newer, err := svc.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: web.ID})
	require.NoError(t, err)
	run := rollingOut(t, e, web, older.ID)
	svc.Stacks.ResumeRuns(ctx)

	upgrade.State = "succeeded"
	reportK3s(t, hostDir, hostagent.K3sRunFile, upgrade)
	status := func(id uuid.UUID) meshdb.DeploymentStatus {
		var d meshdb.Deployment
		require.NoError(t, e.db.First(&d, "id = ?", id).Error)
		return d.Status
	}
	require.Eventually(t, func() bool { return status(older.ID) == meshdb.DeploymentFailed }, 10*time.Second, 50*time.Millisecond)
	view := func() *service.StackRunView {
		v, err := svc.Stacks.GetRun(ctx, run.StackID, run.ID)
		require.NoError(t, err)
		return v
	}
	time.Sleep(6 * time.Second) // a rollout looks every five
	assert.Equal(t, meshdb.StackRunRunning, view().Status)
	require.NoError(t, e.db.Model(&meshdb.Deployment{}).Where("id = ?", newer.ID).Update("status", meshdb.DeploymentSuccess).Error)
	require.Eventually(t, func() bool { return view().Status != meshdb.StackRunRunning }, 10*time.Second, 100*time.Millisecond)
	assert.Equal(t, service.RolloutSucceeded, view().Rollout[0].Status)
}
