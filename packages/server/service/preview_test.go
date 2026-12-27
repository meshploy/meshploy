package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// previewWorld is a project with staging below it: a web and an api built from
// acme/shop, a database, and what GitHub says is open.
type previewWorld struct {
	svcs               *service.Services
	db                 *gorm.DB
	org, prod, staging uuid.UUID
	web, api, pg       meshdb.Service // web and pg in production, api in staging too
	pulls              []service.PullRequest
	err                error
}

func newPreviewWorld(t *testing.T) *previewWorld {
	t.Helper()
	ctx := context.Background()
	w := &previewWorld{db: newTestDB(t)}
	w.svcs = newServices(w.db)
	service.UseK8sForTest(w.svcs, fake.NewSimpleClientset())
	service.UseWorkloadK8sForTest(w.svcs, fake.NewSimpleClientset())
	service.UsePullsForTest(w.svcs, func(repo string) ([]service.PullRequest, error) {
		if repo != "acme/shop" {
			return nil, nil
		}
		return w.pulls, w.err
	})
	mk := func(v any) { t.Helper(); require.NoError(t, w.db.Create(v).Error) }

	w.org = seedOrg(t, w.db, "acme", nil)
	require.NoError(t, w.svcs.Features.Set(ctx, w.org, service.FeaturePreviews, true))
	domain := meshdb.Domain{OrganizationID: w.org, BaseDomain: "acme.test", IsPrimary: true, Verified: true}
	mk(&domain)
	mk(&meshdb.RegistryIntegration{OrganizationID: w.org, Name: "r", Provider: meshdb.RegistryCustom, Endpoint: "127.0.0.1:1"})
	git := meshdb.GitIntegration{OrganizationID: w.org, Provider: "github", AuthMethod: "app", Name: "gh", Connected: true}
	mk(&git)
	project, err := w.svcs.Projects.Create(ctx, w.org, "Shop", "shop")
	require.NoError(t, err)
	w.prod = project.ID
	staging, err := w.svcs.Projects.CreateLevel(ctx, w.prod, "staging", w.prod, false)
	require.NoError(t, err)
	w.staging = staging.ID

	w.pg = meshdb.Service{ProjectID: w.prod, Name: "pg", Slug: "pg", Type: meshdb.ServiceTypeDatabase, Image: "postgres:16"}
	mk(&w.pg)
	mk(&meshdb.DatabaseConfig{ServiceID: w.pg.ID, Engine: meshdb.DatabasePostgres, Version: "16", Slug: "pg-1a2b", DBName: "shop", DBUser: "shop", DBPassword: "production-password", StorageGB: 1})
	mk(&meshdb.ServicePort{ServiceID: w.pg.ID, Name: "db", Port: 5432, IsPrimary: true, NodePort: 30432})
	require.NoError(t, w.svcs.VariableGroups.UpsertSystemGroup(ctx, &w.pg, "shop"))

	app := func(name string) meshdb.Service {
		sv := meshdb.Service{ProjectID: w.prod, Name: name, Slug: name, Type: meshdb.ServiceTypeApplication}
		mk(&sv)
		mk(&meshdb.ServicePort{ServiceID: sv.ID, Name: "http", Port: 3000, IsHTTP: true, IsPrimary: true})
		mk(&meshdb.BuildConfig{ServiceID: sv.ID, Builder: "dockerfile", GitIntegrationID: &git.ID, GitRepo: "acme/Shop", Branch: "main", AutoDeploy: true})
		return sv
	}
	w.web, w.api = app("web"), app("api")
	// Another repository's service, which a pull request here never builds.
	other := app("other")
	require.NoError(t, w.db.Model(&meshdb.BuildConfig{}).Where("service_id = ?", other.ID).Update("git_repo", "acme/other").Error)

	// One route leads to both: the site, and its API under /api.
	route := meshdb.Route{OrganizationID: w.org, ProjectID: w.prod, DomainID: &domain.ID, Zone: meshdb.RouteZonePublic, Subdomain: "app", Hostname: "app.acme.test", Published: true}
	mk(&route)
	mk(&meshdb.RouteTarget{RouteID: route.ID, Path: "/", ServiceID: &w.web.ID, TargetIP: "10.0.0.1", TargetPort: 30001})
	mk(&meshdb.RouteTarget{RouteID: route.ID, Path: "/api", ServiceID: &w.api.ID, ServicePort: 3000, TargetIP: "10.0.0.1", TargetPort: 30002})
	return w
}

func (w *previewWorld) usesDatabase(t *testing.T, sv, database meshdb.Service) {
	t.Helper()
	var g meshdb.VariableGroup
	require.NoError(t, w.db.First(&g, "service_id = ?", database.ID).Error)
	require.NoError(t, w.db.Create(&meshdb.ServiceVariableGroup{ServiceID: sv.ID, GroupID: g.ID}).Error)
}

func (w *previewWorld) enable(t *testing.T, in service.PreviewSettingsInput) {
	t.Helper()
	_, err := w.svcs.Previews.Enable(context.Background(), w.prod, in)
	require.NoError(t, err)
}

func (w *previewWorld) sync(t *testing.T) map[int]service.PreviewView {
	t.Helper()
	require.NoError(t, w.svcs.Previews.Sync(context.Background(), w.prod))
	return w.list(t)
}

func (w *previewWorld) list(t *testing.T) map[int]service.PreviewView {
	t.Helper()
	views, err := w.svcs.Previews.List(context.Background(), w.prod)
	require.NoError(t, err)
	out := map[int]service.PreviewView{}
	for _, v := range views {
		out[v.Number] = v
	}
	return out
}

// in is a level's own copy of a service.
func (w *previewWorld) in(t *testing.T, level *uuid.UUID, name string) meshdb.Service {
	t.Helper()
	require.NotNil(t, level)
	var sv meshdb.Service
	require.NoError(t, w.db.First(&sv, "project_id = ? AND name = ?", *level, name).Error)
	return sv
}

func pull(number int, commit string) service.PullRequest {
	return service.PullRequest{Number: number, Title: "Change", Branch: "change", Commit: commit, UpdatedAt: time.Now()}
}

// The repositories previews are made of: those a connection lists the pull
// requests of, the same with previews off as on. A changed setting is yet to
// be checked.
func TestPreviewReposAreThoseWithPullRequestsToRead(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	repos, err := w.svcs.Previews.Repos(ctx, w.prod)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/other", "acme/shop"}, repos)

	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	repos, err = w.svcs.Previews.Repos(ctx, w.prod)
	require.NoError(t, err)
	require.Equal(t, []string{"acme/other", "acme/shop"}, repos)

	w.sync(t)
	set, err := w.svcs.Previews.Settings(ctx, w.prod)
	require.NoError(t, err)
	require.NotNil(t, set.CheckedAt)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging, MaxActive: 2})
	set, err = w.svcs.Previews.Settings(ctx, w.prod)
	require.NoError(t, err)
	require.Nil(t, set.CheckedAt)

	for provider, want := range map[string][]string{
		"gitlab": {"acme/other", "acme/shop"}, "gitea": {"acme/other", "acme/shop"}, "bitbucket": {},
	} {
		require.NoError(t, w.db.Model(&meshdb.GitIntegration{}).Where("organization_id = ?", w.org).
			Updates(map[string]any{"auth_method": "pat", "provider": provider, "base_url": "http://127.0.0.1:1"}).Error)
		repos, err = w.svcs.Previews.Repos(ctx, w.prod)
		require.NoError(t, err)
		require.Equal(t, want, repos, provider)
	}
}

// A repository of the same path on another host is another repository: its
// service is not built from a pull request here.
func TestAPreviewLeavesOutTheSamePathOnAnotherHost(t *testing.T) {
	w := newPreviewWorld(t)
	lab := meshdb.GitIntegration{OrganizationID: w.org, Provider: "gitlab", AuthMethod: "pat", Name: "gl", BaseURL: "http://127.0.0.1:1"}
	require.NoError(t, w.db.Create(&lab).Error)
	require.NoError(t, w.db.Model(&meshdb.BuildConfig{}).Where("service_id = ?", w.web.ID).Update("git_integration_id", lab.ID).Error)
	// The same repository through another connection, by its whole address.
	second := meshdb.GitIntegration{OrganizationID: w.org, Provider: "github", AuthMethod: "app", Name: "gh2"}
	require.NoError(t, w.db.Create(&second).Error)
	require.NoError(t, w.db.Model(&meshdb.BuildConfig{}).Where("service_id = (SELECT id FROM services WHERE name = 'other')").
		Updates(map[string]any{"git_integration_id": second.ID, "git_repo": "https://github.com/acme/shop"}).Error)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	w.pulls = []service.PullRequest{pull(12, "aaaaaaaaaa")}
	var names []string
	for _, sv := range w.sync(t)[12].Services {
		names = append(names, sv.Name)
	}
	assert.ElementsMatch(t, []string{"api", "other"}, names)

	// A merge request GitLab has no commit for yet starts nothing, and one
	// that had a preview keeps it.
	w.pulls = []service.PullRequest{pull(12, ""), pull(13, "")}
	views := w.sync(t)
	require.Len(t, views, 1)
	assert.Equal(t, "aaaaaaaaaa", views[12].Commit)
	assert.Equal(t, meshdb.PreviewLive, views[12].Status)
}

// An open pull request gets a level of its own with the services of its
// repository, building its commit; a push builds the next; closing it leaves
// nothing behind.
func TestAPullRequestIsPreviewedUntilItCloses(t *testing.T) {
	w := newPreviewWorld(t)
	assert.ErrorIs(t, w.svcs.Previews.Sync(context.Background(), w.prod), service.ErrPreviewsOff)
	require.NoError(t, w.db.Model(&w.web).Updates(map[string]any{"run_once": true, "run_retries": 2}).Error)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})

	fork := pull(13, "f00d")
	fork.Fork = true
	w.pulls = []service.PullRequest{pull(12, "aaaaaaaaaa"), fork}
	views := w.sync(t)
	require.Len(t, views, 1, "a fork's pull request is not previewed")
	p := views[12]
	assert.Equal(t, meshdb.PreviewLive, p.Status)
	assert.Empty(t, p.Error)
	assert.Equal(t, "pr-12", p.LevelName)
	assert.Equal(t, []string{"app-pr-12.acme.test"}, p.Hostnames)
	require.Len(t, p.Services, 2, "the repository's services and no other")

	var level meshdb.Project
	require.NoError(t, w.db.First(&level, "id = ?", *p.LevelID).Error)
	assert.Equal(t, "shop-pr-12", level.Slug)
	assert.Equal(t, w.staging, *level.PreviewOf)

	web, api := w.in(t, p.LevelID, "web"), w.in(t, p.LevelID, "api")
	assert.True(t, web.RunOnce, "a service that runs once does so in its copy")
	assert.EqualValues(t, 2, web.RunRetries)
	var bc meshdb.BuildConfig
	require.NoError(t, w.db.First(&bc, "service_id = ?", web.ID).Error)
	assert.Equal(t, "change", bc.Branch)
	assert.False(t, bc.AutoDeploy, "a push to its branch is built once, by the sync")
	var deps []meshdb.Deployment
	require.NoError(t, w.db.Order("created_at").Find(&deps, "service_id = ?", web.ID).Error)
	require.Len(t, deps, 1)
	assert.Equal(t, "aaaaaaa", deps[0].SourceCommit)

	// Both of the route's paths lead to the preview's own copies.
	var targets []meshdb.RouteTarget
	require.NoError(t, w.db.Joins("JOIN routes ON routes.id = route_targets.route_id").
		Where("routes.project_id = ?", level.ID).Order("path").Find(&targets).Error)
	require.Len(t, targets, 2)
	assert.Equal(t, web.ID, *targets[0].ServiceID)
	assert.Equal(t, api.ID, *targets[1].ServiceID)
	assert.Empty(t, targets[1].TargetIP, "not the original's address")
	assert.Equal(t, 3000, targets[1].ServicePort, "the port the route names, not the service's primary")

	// Nothing new: nothing built.
	w.sync(t)
	var n int64
	w.db.Model(&meshdb.Deployment{}).Where("service_id = ?", web.ID).Count(&n)
	assert.EqualValues(t, 1, n)

	// A push builds the new commit in the same level, and stops the old build.
	require.NoError(t, w.db.Model(&meshdb.Deployment{}).Where("id = ?", deps[0].ID).Update("status", meshdb.DeploymentBuilding).Error)
	w.pulls[0].Commit = "bbbbbbbbbb"
	assert.Equal(t, p.LevelID, w.sync(t)[12].LevelID)
	require.NoError(t, w.db.Order("created_at").Find(&deps, "service_id = ?", web.ID).Error)
	require.Len(t, deps, 2)
	assert.Equal(t, meshdb.DeploymentFailed, deps[0].Status)
	assert.Contains(t, deps[0].Log, "newer commit")
	assert.Equal(t, "bbbbbbb", deps[1].SourceCommit)

	// GitHub not answering is not every pull request closing.
	w.err = errors.New("GitHub is down")
	assert.ErrorContains(t, w.svcs.Previews.Sync(context.Background(), w.prod), "GitHub is down")
	require.Len(t, w.list(t), 1)
	set, err := w.svcs.Previews.Settings(context.Background(), w.prod)
	require.NoError(t, err)
	assert.Contains(t, set.LastError, "GitHub is down")

	w.err, w.pulls = nil, nil
	assert.Empty(t, w.sync(t))
	for _, model := range []any{&meshdb.Service{}, &meshdb.Route{}} {
		w.db.Model(model).Where("project_id = ?", level.ID).Count(&n)
		assert.Zero(t, n)
	}
	assert.Error(t, w.db.First(&meshdb.Project{}, "id = ?", level.ID).Error)
}

// A pull request opened again before the cluster let go of its last namespace
// waits for it, instead of failing to build there.
func TestAPreviewWaitsForItsOldNamespace(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	cluster := fake.NewSimpleClientset(&corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "shop-pr-12"}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceTerminating}})
	service.UseK8sForTest(w.svcs, cluster)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	w.pulls = []service.PullRequest{pull(12, "a1")}
	p := w.sync(t)[12]
	assert.Equal(t, meshdb.PreviewWaiting, p.Status)
	assert.Nil(t, p.LevelID)

	require.NoError(t, cluster.CoreV1().Namespaces().Delete(ctx, "shop-pr-12", metav1.DeleteOptions{}))
	p = w.sync(t)[12]
	assert.Equal(t, meshdb.PreviewLive, p.Status)
	assert.Empty(t, p.Error)
}

// Previews are limited in number and in time, and one a person deleted stays
// deleted until the next push.
func TestPreviewsAreLimited(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	_, err := w.svcs.Previews.Enable(ctx, w.prod, service.PreviewSettingsInput{BaseLevelID: w.staging, MaxActive: 21})
	assert.ErrorIs(t, err, service.ErrPreviewLimits)
	_, err = w.svcs.Previews.Enable(ctx, w.prod, service.PreviewSettingsInput{BaseLevelID: uuid.New()})
	assert.ErrorIs(t, err, service.ErrPreviewBase)
	_, err = w.svcs.Previews.Enable(ctx, w.staging, service.PreviewSettingsInput{BaseLevelID: w.staging})
	assert.ErrorIs(t, err, service.ErrPreviewsOnLevel)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging, MaxActive: 1})

	stale := pull(1, "a1")
	stale.UpdatedAt = time.Now().Add(-8 * 24 * time.Hour)
	older := pull(2, "a2")
	older.UpdatedAt = time.Now().Add(-time.Hour)
	w.pulls = []service.PullRequest{stale, older, pull(3, "a3")}
	views := w.sync(t)
	assert.Equal(t, meshdb.PreviewIdle, views[1].Status)
	assert.Equal(t, meshdb.PreviewWaiting, views[2].Status)
	assert.Equal(t, meshdb.PreviewLive, views[3].Status)

	// Newer activity does not take a running preview's place.
	w.pulls[1].UpdatedAt = time.Now().Add(time.Minute)
	views = w.sync(t)
	assert.Equal(t, meshdb.PreviewWaiting, views[2].Status)

	// Removed by hand, it gives its place up until it is pushed to.
	require.NoError(t, w.svcs.Previews.Remove(ctx, w.prod, views[3].ID))
	views = w.sync(t)
	assert.Equal(t, meshdb.PreviewRemoved, views[3].Status)
	assert.Equal(t, meshdb.PreviewLive, views[2].Status)
	w.pulls = []service.PullRequest{stale, pull(3, "b3")}
	views = w.sync(t)
	assert.Equal(t, meshdb.PreviewLive, views[3].Status, "2 closed, and 3 was pushed to")
	assert.NotContains(t, views, 2)

	// Deleting its level as a level counts as removing it.
	_, err = w.svcs.Promotions.DeleteLevel(ctx, *views[3].LevelID)
	require.NoError(t, err)
	assert.Equal(t, meshdb.PreviewRemoved, w.sync(t)[3].Status)

	// Left alone, a live one goes; something happening brings it back.
	w.pulls = []service.PullRequest{pull(3, "c3")}
	require.Equal(t, meshdb.PreviewLive, w.sync(t)[3].Status)
	w.pulls[0].UpdatedAt = stale.UpdatedAt
	views = w.sync(t)
	assert.Equal(t, meshdb.PreviewIdle, views[3].Status)
	assert.Nil(t, views[3].LevelID)
	w.pulls[0].UpdatedAt = time.Now()
	assert.Equal(t, meshdb.PreviewLive, w.sync(t)[3].Status)

	require.NoError(t, w.svcs.Previews.Disable(ctx, w.prod))
	assert.Empty(t, w.list(t))
	var levels int64
	w.db.Model(&meshdb.Project{}).Where("preview_of IS NOT NULL").Count(&levels)
	assert.Zero(t, levels)
}

// A preview uses the copied level's database when that level has its own, and
// an empty one otherwise: never production's, unless its settings say so.
func TestAPreviewStaysOffProductionsDatabase(t *testing.T) {
	ctx := context.Background()
	env := func(w *previewWorld, sv meshdb.Service) string {
		vars, err := w.svcs.VariableGroups.CollectEnvVars(ctx, sv.ID)
		require.NoError(t, err)
		return vars["PG_URL"]
	}

	t.Run("borrowed by staging from production", func(t *testing.T) {
		w := newPreviewWorld(t)
		w.usesDatabase(t, w.web, w.pg)
		w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
		w.pulls = []service.PullRequest{pull(12, "a1")}
		p := w.sync(t)[12]
		require.Empty(t, p.Error)
		own, web := w.in(t, p.LevelID, "pg"), w.in(t, p.LevelID, "web")
		assert.Equal(t, w.pg.ID, *own.LineageID)
		url := env(w, web)
		assert.Contains(t, url, "shop-pr-12.svc")
		assert.NotContains(t, url, "production-password")

		// Another preview has another, and a push makes no second.
		w.pulls = []service.PullRequest{pull(12, "a2"), pull(14, "b1")}
		views := w.sync(t)
		require.Empty(t, views[12].Error)
		assert.Contains(t, env(w, w.in(t, views[14].LevelID, "web")), "shop-pr-14.svc")

		// Without its own it is refused, rather than given production's.
		require.NoError(t, w.svcs.Workloads.Delete(ctx, own.ID))
		_, err := w.svcs.Deployments.Trigger(ctx, service.TriggerInput{ServiceID: web.ID})
		assert.ErrorIs(t, err, service.ErrPreviewProductionDatabase)

		// Production and staging still use production's.
		assert.Contains(t, env(w, w.web), "production-password")
	})

	t.Run("staging's own", func(t *testing.T) {
		w := newPreviewWorld(t)
		w.usesDatabase(t, w.web, w.pg)
		_, err := w.svcs.Promotions.OwnDatabase(ctx, w.staging, w.pg.ID, false)
		require.NoError(t, err)
		w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
		w.pulls = []service.PullRequest{pull(12, "a1")}
		p := w.sync(t)[12]
		require.Empty(t, p.Error)
		require.Len(t, p.Services, 2, "no database of its own")
		assert.Contains(t, env(w, w.in(t, p.LevelID, "web")), "shop-staging.svc")
	})

	t.Run("copying production", func(t *testing.T) {
		w := newPreviewWorld(t)
		w.usesDatabase(t, w.web, w.pg)
		w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.prod})
		w.pulls = []service.PullRequest{pull(12, "a1")}
		p := w.sync(t)[12]
		require.Empty(t, p.Error)
		assert.Contains(t, env(w, w.in(t, p.LevelID, "web")), "shop-pr-12.svc")

		w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.prod, UseProductionDatabase: true})
		p = w.list(t)[12]
		assert.Equal(t, meshdb.PreviewWaiting, p.Status, "to be made again under the new rule")
		assert.Nil(t, p.LevelID)
		p = w.sync(t)[12]
		require.Empty(t, p.Error)
		assert.Contains(t, env(w, w.in(t, p.LevelID, "web")), "production-password")
	})

	t.Run("typed into a variable", func(t *testing.T) {
		for _, typed := range []string{
			"DATABASE_URL=postgres://u:p@pg-1a2b.shop.svc.cluster.local:5432/shop",
			"DATABASE_URL=postgres://u:p@pg.shop:5432/shop",
			"DATABASE_URL=postgres://u:p@100.64.0.1:30432/shop",
		} {
			w := newPreviewWorld(t)
			require.NoError(t, w.db.Model(&meshdb.Service{}).Where("id = ?", w.web.ID).Update("env_vars", meshdb.EncryptedString(typed)).Error)
			w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
			w.pulls = []service.PullRequest{pull(12, "a1")}
			p := w.sync(t)[12]
			assert.Contains(t, p.Error, "web has the address of pg in production", typed)
			var n int64
			w.db.Model(&meshdb.Deployment{}).Where("service_id = ?", w.in(t, p.LevelID, "web").ID).Count(&n)
			assert.Zero(t, n, "nothing was built or started")
			w.db.Model(&meshdb.Deployment{}).Where("service_id = ?", w.in(t, p.LevelID, "api").ID).Count(&n)
			assert.EqualValues(t, 1, n, "the other service is fine")
		}
	})
}

// A preview is not a level of the chain: it is not listed, numbered, promoted
// through or borrowed from, and it goes with the level it copies or with the
// project.
func TestAPreviewIsNotALevel(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	w.usesDatabase(t, w.web, w.pg)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	w.pulls = []service.PullRequest{pull(12, "a1")}
	level := *w.sync(t)[12].LevelID

	_, err := w.svcs.Projects.CreateLevel(ctx, w.prod, "dev", level, false)
	assert.ErrorIs(t, err, service.ErrIsPreview)
	_, err = w.svcs.Projects.RenameLevel(ctx, level, "other")
	assert.ErrorIs(t, err, service.ErrIsPreview)
	_, err = w.svcs.Promotions.CopyToLevel(ctx, w.api.ID, level)
	assert.ErrorIs(t, err, service.ErrIsPreview)
	_, err = w.svcs.Promotions.BringDown(ctx, w.api.ID, level)
	assert.ErrorIs(t, err, service.ErrIsPreview)
	_, err = w.svcs.Promotions.CreateGroup(ctx, w.prod, service.GroupInput{Name: "g", ServiceIDs: []uuid.UUID{w.web.ID}, Path: []uuid.UUID{level, w.prod}})
	assert.ErrorIs(t, err, service.ErrGroupPath)

	dev, err := w.svcs.Projects.CreateLevel(ctx, w.prod, "dev", w.staging, false)
	require.NoError(t, err)
	levels, err := w.svcs.Projects.Levels(ctx, level)
	require.NoError(t, err)
	assert.Equal(t, []string{"production", "staging", "dev"}, names(levels))
	listed, err := w.svcs.Projects.ListWithCounts(ctx, w.org, service.ProjectListOptions{})
	require.NoError(t, err)
	for _, p := range listed {
		if p.ID == w.prod {
			assert.Len(t, p.Levels, 2)
		}
	}

	// dev's web uses production's database, not the preview's; and the preview
	// does not use dev's, which is below the level it copies.
	_, err = w.svcs.Promotions.OwnDatabase(ctx, dev.ID, w.pg.ID, false)
	require.NoError(t, err)
	vars, err := w.svcs.VariableGroups.CollectEnvVars(ctx, w.in(t, &level, "web").ID)
	require.NoError(t, err)
	assert.Contains(t, vars["PG_HOST"], "shop-pr-12.svc")

	_, err = w.svcs.Promotions.DeleteLevel(ctx, dev.ID)
	require.NoError(t, err)
	var preview meshdb.Project
	require.NoError(t, w.db.First(&preview, "id = ?", level).Error, "a level it does not copy goes without it")
	assert.Equal(t, meshdb.PreviewEnvLevel, preview.EnvLevel)

	_, err = w.svcs.Promotions.DeleteLevel(ctx, w.staging)
	require.NoError(t, err)
	assert.Error(t, w.db.First(&meshdb.Project{}, "id = ?", level).Error)
	assert.ErrorIs(t, w.svcs.Previews.Sync(ctx, w.prod), service.ErrPreviewsOff)

	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.prod})
	level = *w.sync(t)[12].LevelID
	require.NoError(t, w.svcs.Promotions.DeleteProject(ctx, w.prod), "previews do not hold a project back")
	assert.Error(t, w.db.First(&meshdb.Project{}, "id = ?", level).Error)
}
