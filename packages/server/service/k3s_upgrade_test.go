package service_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/server/scaleset"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	reportK3s(t, hostDir, hostagent.K3sFile, hostagent.K3sReport{Current: "v1.37.3+k3s1", Next: "v1.37.4+k3s1", Machines: []hostagent.K3sMachine{{Name: "box"}}})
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
	done.ID = "3"
	reportK3s(t, hostDir, hostagent.K3sRunFile, done)
	require.Eventually(t, func() bool { return len(told()) == 2 }, 5*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"cluster.upgrade_failed", "cluster.upgraded"}, told())
}
