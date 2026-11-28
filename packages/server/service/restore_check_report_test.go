package service_test

import (
	"context"
	"testing"
	"time"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

// A linked install tells its account plane how its backups were last proved:
// a database counts by its newest restore check of the past week, so one that
// failed and then passed is proved, one that passed and then failed is
// failing, and one last checked long ago is neither.
func TestFleetReportSaysHowBackupsWereProved(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)

	org := meshdb.Organization{Name: "proved", Slug: "proved"}
	require.NoError(t, gdb.Create(&org).Error)
	project, err := svcs.Projects.Create(ctx, org.ID, "proved", "proved")
	require.NoError(t, err)
	storage := meshdb.StorageIntegration{
		OrganizationID: org.ID, Name: "s3", Provider: "s3", Bucket: "b",
		Endpoint: "https://example.invalid", AccessKeyID: "k", SecretAccessKey: "s",
	}
	require.NoError(t, gdb.Create(&storage).Error)

	now := time.Now()
	database := func(name string, checks ...meshdb.RestoreCheckStatus) {
		t.Helper()
		svc, err := svcs.Workloads.Create(ctx, project.ID, service.CreateWorkloadInput{
			Name: name, Type: meshdb.ServiceTypeDatabase, Engine: meshdb.DatabasePostgres,
			DBName: "app", DBUser: "app", DBPassword: "pass",
		})
		require.NoError(t, err)
		cfg, err := svcs.Backups.Create(ctx, org.ID, svc.ID, service.CreateBackupInput{
			StorageIntegrationID: storage.ID, Schedule: "0 2 * * *", RetentionDays: 7, PathPrefix: name,
		})
		require.NoError(t, err)
		// Oldest first, a day apart, the newest an hour ago.
		for i, st := range checks {
			at := now.Add(-time.Hour - time.Duration(len(checks)-1-i)*24*time.Hour)
			if name == "stale" {
				at = now.Add(-10 * 24 * time.Hour)
			}
			end := at.Add(time.Minute)
			require.NoError(t, gdb.Create(&meshdb.RestoreCheck{
				BackupConfigID: cfg.ID, ServiceID: svc.ID, Key: "k", Status: st, StartedAt: at, FinishedAt: &end,
			}).Error)
		}
	}
	database("fixed", meshdb.RestoreCheckFailed, meshdb.RestoreCheckPassed)
	database("broken", meshdb.RestoreCheckPassed, meshdb.RestoreCheckFailed)
	database("stale", meshdb.RestoreCheckPassed)
	database("unchecked")

	r := svcs.Fleet.Report(ctx)
	require.Equal(t, 4, r.Backups.Scheduled)
	require.Equal(t, 1, r.Backups.Proved, "fixed is proved; stale was checked too long ago")
	require.Equal(t, 1, r.Backups.RestoreFailing, "broken's newest check failed")
	require.NotNil(t, r.Backups.LastProved)
	require.WithinDuration(t, now.Add(-time.Hour+time.Minute), *r.Backups.LastProved, time.Second)
}
