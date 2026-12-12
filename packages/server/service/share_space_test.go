package service_test

import (
	"context"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// publicLimit refuses a project's public shares past max, as an edition's
// limit would.
type publicLimit struct {
	max   int
	asked []uuid.UUID
}

func (l *publicLimit) CheckProjectQuota(_ context.Context, q service.ProjectQuota) error {
	if q.Kind != service.QuotaPublic {
		return nil
	}
	l.asked = append(l.asked, q.ProjectID)
	if len(l.asked) > l.max {
		return huma.Error422UnprocessableEntity("this space has no public addresses left")
	}
	return nil
}

func (l *publicLimit) StorageDefault(_ context.Context, _ uuid.UUID, fallback int) int {
	return fallback
}

// spaceShareWorld is a share world whose laptop joined a project, a space,
// with a domain reserved for it, and ravi may deploy there.
func spaceShareWorld(t *testing.T) (*shareWorld, meshdb.Project) {
	t.Helper()
	w := newShareWorld(t)
	space := meshdb.Project{OrganizationID: w.org, Name: "Ravi's space", Slug: "ravi-space"}
	require.NoError(t, w.db.Create(&space).Error)
	require.NoError(t, w.db.Create(&meshdb.Domain{OrganizationID: w.org, BaseDomain: "ravi.eu.cloud.test",
		Verified: true, DNSMode: "ondemand", ProjectID: &space.ID}).Error)
	require.NoError(t, w.svcs.Permissions.Grant(context.Background(), w.org, w.ravi.ID, space.ID, meshdb.ResourceProject, meshdb.ActionDeploy))
	require.NoError(t, w.db.Model(&w.laptop).Update("project_id", space.ID).Error)
	return w, space
}

// A computer joined to a space shares into that space, at an address on the
// space's own domain, never the member's personal project or the primary.
func TestAShareBelongsToItsSpace(t *testing.T) {
	ctx := context.Background()
	w, space := spaceShareWorld(t)

	sh, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000})
	require.NoError(t, err)
	assert.Equal(t, "3000-ravi.internal.ravi.eu.cloud.test", sh.Hostname)
	var route meshdb.Route
	require.NoError(t, w.db.First(&route, "id = ?", sh.ID).Error)
	assert.Equal(t, space.ID, route.ProjectID)
	var personal int64
	w.db.Model(&meshdb.Project{}).Where("personal_of = ?", w.ravi.ID).Count(&personal)
	assert.Zero(t, personal, "no personal project is made for a space's share")

	// With no domain of its own the space uses the primary, still in the space.
	require.NoError(t, w.svcs.Shares.Stop(ctx, w.org, w.ravi.ID, sh.ID))
	require.NoError(t, w.db.Where("project_id = ?", space.ID).Delete(&meshdb.Domain{}).Error)
	sh, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 4000})
	require.NoError(t, err)
	assert.Equal(t, "4000-ravi.internal.acme.test", sh.Hostname)

	// Lose the grant, lose sharing from it.
	require.NoError(t, w.svcs.Permissions.Revoke(ctx, w.org, w.ravi.ID, space.ID, meshdb.ResourceProject, meshdb.ActionDeploy))
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 5000})
	assert.Equal(t, 403, shareStatus(err))
}

// In a pool the organisation's switch lets no member share publicly; the
// space's own does, and each public share asks the space's limit, private
// ones never.
func TestASpaceDecidesItsPublicShares(t *testing.T) {
	ctx := context.Background()
	w, space := spaceShareWorld(t)
	limit := &publicLimit{max: 1}
	defer service.UseProjectQuotaCheckersForTest(limit)()
	w.svcs.Shares.SetPool(true)
	require.NoError(t, w.db.Model(&meshdb.Organization{}).Where("id = ?", w.org).Update("members_share_publicly", true).Error)

	_, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, Public: true})
	assert.Equal(t, 403, shareStatus(err), "a pool's organisation switch opens no space")

	_, err = w.svcs.Shares.SetProjectPublic(ctx, w.org, space.ID, true)
	require.NoError(t, err)
	sh, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, Public: true, Name: "demo"})
	require.NoError(t, err)
	assert.Equal(t, "demo-ravi.ravi.eu.cloud.test", sh.Hostname)
	assert.Equal(t, []uuid.UUID{space.ID}, limit.asked)

	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 4000})
	require.NoError(t, err, "a private share is never counted")
	assert.Len(t, limit.asked, 1)
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 5000, Public: true})
	assert.Equal(t, 422, shareStatus(err), "past the space's limit")

	// Outside a pool the organisation's switch still counts for a space.
	_, err = w.svcs.Shares.SetProjectPublic(ctx, w.org, space.ID, false)
	require.NoError(t, err)
	w.svcs.Shares.SetPool(false)
	limit.max = 10
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 6000, Public: true})
	require.NoError(t, err)

	level := meshdb.Project{OrganizationID: w.org, Name: "staging", Slug: "ravi-space-staging", ParentProjectID: &space.ID, EnvLevel: 1, EnvName: "staging"}
	require.NoError(t, w.db.Create(&level).Error)
	_, err = w.svcs.Shares.SetProjectPublic(ctx, w.org, level.ID, true)
	assert.Equal(t, 422, shareStatus(err), "a level follows its project")
}
