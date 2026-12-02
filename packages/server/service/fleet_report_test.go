package service_test

import (
	"context"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/stretchr/testify/require"
)

// A report counts as failing only the services that should run and do not:
// one stopped on purpose, deploying, or finished is not trouble.
func TestFleetReportCountsFailingServices(t *testing.T) {
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	ctx := context.Background()

	org := meshdb.Organization{Name: "Acme", Slug: "acme"}
	require.NoError(t, gdb.Create(&org).Error)
	shop := meshdb.Project{OrganizationID: org.ID, Name: "shop", Slug: "shop"}
	require.NoError(t, gdb.Create(&shop).Error)
	for name, st := range map[string]meshdb.ServiceStatus{
		"web":     meshdb.ServiceRunning,
		"worker":  meshdb.ServiceFailed,
		"old":     meshdb.ServiceStopped,
		"api":     meshdb.ServiceDeploying,
		"migrate": meshdb.ServiceCompleted,
	} {
		require.NoError(t, gdb.Create(&meshdb.Service{ProjectID: shop.ID, Name: name, Slug: name, Status: st}).Error)
	}

	r := svcs.Fleet.Report(ctx)
	require.Equal(t, 1, r.Services.N)
	require.Equal(t, 5, r.Services.Total)
	require.NotNil(t, r.ServicesFailing)
	require.Equal(t, 1, *r.ServicesFailing)
}
