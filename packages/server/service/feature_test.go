package service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

func features(t *testing.T, svcs *service.Services, org uuid.UUID) map[service.WorkspaceFeature]service.WorkspaceFeatureView {
	t.Helper()
	list, err := svcs.Features.List(context.Background(), org)
	require.NoError(t, err)
	out := map[service.WorkspaceFeature]service.WorkspaceFeatureView{}
	for _, f := range list {
		out[f.Key] = f
	}
	return out
}

func TestRunnersAreMadeOnlyWhileOnAndStayOnWhileUsed(t *testing.T) {
	ctx, gdb, svcs, _, _, ids := runnerFixture(t)
	fresh := seedOrg(t, gdb, "fresh", nil)
	for key, f := range features(t, svcs, fresh) {
		assert.False(t, f.Enabled, "%s starts off", key)
		assert.Empty(t, f.UsedBy)
	}

	in := service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app}
	require.NoError(t, svcs.Features.Set(ctx, ids.org, service.FeatureRunners, false))
	_, err := svcs.Runners.CreatePool(ctx, ids.org, in)
	assert.ErrorIs(t, err, service.ErrFeatureOff)
	_, _, _, err = svcs.GitIntegrations.InitGitHubRunnersApp(ctx, ids.org, "acme", nil)
	assert.ErrorIs(t, err, service.ErrFeatureOff)

	require.NoError(t, svcs.Features.Set(ctx, ids.org, service.FeatureRunners, true))
	assert.False(t, features(t, svcs, fresh)[service.FeatureRunners].Enabled, "one workspace's switch is not another's")
	pool, err := svcs.Runners.CreatePool(ctx, ids.org, in)
	require.NoError(t, err)

	err = svcs.Features.Set(ctx, ids.org, service.FeatureRunners, false)
	require.ErrorIs(t, err, service.ErrFeatureInUse)
	assert.Equal(t, "still in use: 1 runner pool. First remove it", err.Error())
	runners := features(t, svcs, ids.org)[service.FeatureRunners]
	assert.True(t, runners.Enabled)
	assert.Equal(t, []service.WorkspaceFeatureUser{{ID: pool.ID, Name: "ci"}}, runners.UsedBy)

	require.NoError(t, svcs.Runners.DeletePool(ctx, ids.org, pool.ID))
	assert.True(t, features(t, svcs, ids.org)[service.FeatureRunners].Enabled, "it stays on when its last pool goes")
	require.NoError(t, svcs.Features.Set(ctx, ids.org, service.FeatureRunners, false))

	assert.ErrorIs(t, svcs.Features.Set(ctx, ids.org, "nothing", true), service.ErrFeatureUnknown)
	assert.Error(t, svcs.Features.Set(ctx, uuid.New(), service.FeatureRunners, true))
}

// A workspace from before the switch had its pools made with no feature on.
func TestAnUpgradeTurnsRunnersOnWherePoolsAre(t *testing.T) {
	ctx, gdb, svcs, _, _, ids := runnerFixture(t)
	other := seedOrg(t, gdb, "other", nil)
	_, err := svcs.Runners.CreatePool(ctx, ids.org, service.RunnerPoolInput{Name: "ci", GitIntegrationID: ids.app})
	require.NoError(t, err)
	require.NoError(t, gdb.Model(&meshdb.Organization{}).Where("id = ?", ids.org).Update("runners_enabled", false).Error)

	require.NoError(t, meshdb.Migrate(gdb))
	assert.True(t, features(t, svcs, ids.org)[service.FeatureRunners].Enabled)
	assert.False(t, features(t, svcs, other)[service.FeatureRunners].Enabled)
}

func TestAProjectPreviewsOnlyWhereTheWorkspaceDoes(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	require.NoError(t, w.svcs.Features.Set(ctx, w.org, service.FeaturePreviews, false))
	in := service.PreviewSettingsInput{BaseLevelID: w.staging}
	_, err := w.svcs.Previews.Enable(ctx, w.prod, in)
	assert.ErrorIs(t, err, service.ErrFeatureOff)

	require.NoError(t, w.svcs.Features.Set(ctx, w.org, service.FeaturePreviews, true))
	w.enable(t, in)
	previews := features(t, w.svcs, w.org)[service.FeaturePreviews]
	assert.Equal(t, []service.WorkspaceFeatureUser{{ID: w.prod, Name: "Shop"}}, previews.UsedBy)
	assert.ErrorIs(t, w.svcs.Features.Set(ctx, w.org, service.FeaturePreviews, false), service.ErrFeatureInUse)

	require.NoError(t, w.svcs.Previews.Disable(ctx, w.prod))
	require.NoError(t, w.svcs.Features.Set(ctx, w.org, service.FeaturePreviews, false))
}
