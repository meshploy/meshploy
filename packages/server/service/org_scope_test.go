package service_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a request names by id in its body is its own organization's: another
// organization's domain, registry, storage, project or member is not found,
// as one that exists nowhere.
func TestAnIDInABodyIsTheOrganizations(t *testing.T) {
	ctx := context.Background()
	gdb := newTestDB(t)
	svcs := newServices(gdb)
	home := meshdb.Organization{Name: "home", Slug: "home"}
	away := meshdb.Organization{Name: "away", Slug: "away"}
	require.NoError(t, gdb.Create(&home).Error)
	require.NoError(t, gdb.Create(&away).Error)
	shop, err := svcs.Projects.Create(ctx, home.ID, "shop", "shop")
	require.NoError(t, err)
	theirProject, err := svcs.Projects.Create(ctx, away.ID, "bank", "bank")
	require.NoError(t, err)
	app, err := svcs.Workloads.Create(ctx, shop.ID, service.CreateWorkloadInput{Name: "app", Image: "nginx:1"})
	require.NoError(t, err)
	volume, err := svcs.Volumes.Create(ctx, shop.ID, "data", 1, nil)
	require.NoError(t, err)
	person := meshdb.User{Username: "ravi", Email: "ravi@example.test"}
	stranger := meshdb.User{Username: "stranger", Email: "stranger@example.test"}
	require.NoError(t, gdb.Create(&person).Error)
	require.NoError(t, gdb.Create(&stranger).Error)
	require.NoError(t, gdb.Create(&meshdb.OrganizationMember{OrganizationID: home.ID, UserID: person.ID, Role: meshdb.RoleMember}).Error)
	require.NoError(t, gdb.Create(&meshdb.OrganizationMember{OrganizationID: away.ID, UserID: stranger.ID, Role: meshdb.RoleMember}).Error)

	domain := meshdb.Domain{OrganizationID: away.ID, BaseDomain: "bank.example.test", Verified: true}
	registry := meshdb.RegistryIntegration{OrganizationID: away.ID, Name: "theirs", Provider: "ghcr", Endpoint: "ghcr.io"}
	storage := meshdb.StorageIntegration{OrganizationID: away.ID, Name: "theirs", Provider: "s3", Bucket: "b", Region: "r"}
	require.NoError(t, gdb.Create(&domain).Error)
	require.NoError(t, gdb.Create(&registry).Error)
	require.NoError(t, gdb.Create(&storage).Error)

	for what, err := range map[string]error{
		"a route on its domain": func() error {
			_, err := svcs.Routes.Create(ctx, service.CreateRouteInput{OrgID: home.ID, ProjectID: shop.ID, DomainID: &domain.ID,
				Subdomain: "app", Zone: meshdb.RouteZonePublic})
			return err
		}(),
		"a grant on its project": svcs.Permissions.Grant(ctx, home.ID, person.ID, theirProject.ID, meshdb.ResourceProject, meshdb.ActionView),
		"reach on its project":   svcs.MeshAccess.SetReach(ctx, home.ID, person.ID, meshdb.ResourceProject, theirProject.ID, true),
		"reach for its member":   svcs.MeshAccess.SetReach(ctx, home.ID, stranger.ID, meshdb.ResourceProject, shop.ID, true),
		"a service pushing to its registry": func() error {
			_, err := svcs.Workloads.Create(ctx, shop.ID, service.CreateWorkloadInput{Name: "api", Image: "nginx:1", RegistryIntegrationID: &registry.ID})
			return err
		}(),
		"a service pulling from its registry": func() error {
			_, err := svcs.Workloads.Update(ctx, app.ID, service.UpdateWorkloadInput{UpdatePullRegistry: true, PullRegistryIntegrationID: &registry.ID})
			return err
		}(),
		"a build pushing to its registry": func() error {
			_, err := svcs.Workloads.UpsertBuildConfig(ctx, app.ID, service.UpdateBuildConfigInput{RegistryIntegrationID: &registry.ID})
			return err
		}(),
		"a service's backups in its storage": func() error {
			_, err := svcs.Backups.Create(ctx, home.ID, app.ID, service.CreateBackupInput{StorageIntegrationID: storage.ID, Schedule: "0 3 * * *"})
			return err
		}(),
		"the server's backups in its storage": func() error {
			_, err := svcs.Backups.UpsertSystem(ctx, home.ID, service.UpsertSystemBackupInput{StorageIntegrationID: storage.ID, Schedule: "0 3 * * *"})
			return err
		}(),
		"a volume's backups in its storage": func() error {
			_, err := svcs.Volumes.UpsertBackupConfig(ctx, volume.ID, service.VolumeBackupConfigInput{StorageIntegrationID: storage.ID, Schedule: "0 3 * * *"})
			return err
		}(),
	} {
		var se huma.StatusError
		if assert.True(t, errors.As(err, &se), "%s: %v", what, err) {
			assert.Equal(t, http.StatusNotFound, se.GetStatus(), what)
		}
	}
}
