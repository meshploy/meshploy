package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// built are the commits sent to build for a service, oldest first.
func (w *previewWorld) built(t *testing.T, sv meshdb.Service) string {
	t.Helper()
	var commits []string
	require.NoError(t, w.db.Model(&meshdb.Deployment{}).Where("service_id = ?", sv.ID).Order("created_at").Pluck("source_commit", &commits).Error)
	return strings.Join(commits, " ")
}

// push gives pull request 12 a new commit, its builds so far having ended as
// status says.
func (w *previewWorld) push(t *testing.T, commit string, status meshdb.DeploymentStatus) service.PreviewView {
	t.Helper()
	require.NoError(t, w.db.Model(&meshdb.Deployment{}).Where("1 = 1").Update("status", status).Error)
	w.pulls = []service.PullRequest{pull(12, commit)}
	p := w.sync(t)[12]
	require.Empty(t, p.Error)
	return p
}

// A push builds the services whose watched paths it touches. One whose build
// failed is built whatever changed, and so is every one when what changed
// cannot be told.
func TestAPushBuildsOnlyWhatItTouches(t *testing.T) {
	w := newPreviewWorld(t)
	for _, sv := range []meshdb.Service{w.web, w.api} {
		require.NoError(t, w.db.Model(&meshdb.BuildConfig{}).Where("service_id = ?", sv.ID).
			Update("watch_paths", meshdb.StringArray{sv.Name}).Error)
	}
	var asked []string
	var files []string
	service.UseChangesForTest(w.svcs, func(from, to string) []string { asked = append(asked, from+" "+to); return files })
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})

	files = []string{"docs/readme.md"}
	p := w.push(t, "aaaaaaa1", meshdb.DeploymentSuccess)
	web, api := w.in(t, p.LevelID, "web"), w.in(t, p.LevelID, "api")
	assert.Empty(t, asked, "the first build is of everything")

	files = []string{"api/main.go"}
	w.push(t, "bbbbbbb2", meshdb.DeploymentSuccess)
	assert.Equal(t, []string{"aaaaaaa1 bbbbbbb2"}, asked, "asked once for both services")
	assert.Equal(t, "aaaaaaa", w.built(t, web))
	assert.Equal(t, "aaaaaaa bbbbbbb", w.built(t, api))

	// Web is compared with what it runs, not with the last push.
	asked, files = nil, []string{"web/a.ts"}
	w.push(t, "ccccccc3", meshdb.DeploymentBuilding)
	assert.ElementsMatch(t, []string{"aaaaaaa1 ccccccc3", "bbbbbbb2 ccccccc3"}, asked)
	assert.Equal(t, "aaaaaaa ccccccc", w.built(t, web))
	assert.Equal(t, "aaaaaaa bbbbbbb", w.built(t, api), "its build goes on")
	var running int64
	w.db.Model(&meshdb.Deployment{}).Where("service_id = ? AND status = ?", api.ID, meshdb.DeploymentBuilding).Count(&running)
	assert.NotZero(t, running)

	files = []string{"docs/readme.md"}
	w.push(t, "ddddddd4", meshdb.DeploymentFailed)
	assert.Equal(t, "aaaaaaa bbbbbbb ddddddd", w.built(t, api), "the last one failed")

	files = nil
	w.push(t, "eeeeeee5", meshdb.DeploymentSuccess)
	assert.Equal(t, "aaaaaaa ccccccc ddddddd eeeeeee", w.built(t, web), "nobody could say what changed")
}

// A preview starts with its services' config files and with empty volumes, and
// follows the services it copied: a push brings what changed in them since,
// and leaves alone what someone changed in the preview when nothing did.
func TestAPreviewFollowsWhatItCopied(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	mk := func(v any) { t.Helper(); require.NoError(t, w.db.Create(v).Error) }
	mount := func(sv meshdb.Service, name, path string) {
		v := meshdb.Volume{ProjectID: w.prod, Name: name, Slug: name + "-slug", StorageGB: 3}
		mk(&v)
		mk(&meshdb.VolumeMount{VolumeID: v.ID, ServiceID: sv.ID, MountPath: path})
	}
	conf := meshdb.ConfigFile{ProjectID: w.prod, Name: "app", Path: "/etc/app.conf", Content: "one"}
	mk(&conf)
	mk(&meshdb.ServiceConfigFile{ServiceID: w.web.ID, ConfigFileID: conf.ID})
	mk(&meshdb.ServiceConfigFile{ServiceID: w.api.ID, ConfigFileID: conf.ID})
	mount(w.web, "uploads", "/data")
	require.NoError(t, w.db.Model(&meshdb.BuildConfig{}).Where("service_id = ?", w.web.ID).Update("workspace_build", true).Error)
	watched := meshdb.StringArray{"web"}
	require.NoError(t, w.db.Model(&meshdb.BuildConfig{}).Where("service_id = ?", w.web.ID).Update("watch_paths", watched).Error)
	service.UseChangesForTest(w.svcs, func(string, string) []string { return []string{"docs/readme.md"} })
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})

	files := func(sv meshdb.Service) (out []string) {
		attached, err := w.svcs.ConfigFiles.ForService(ctx, sv.ID)
		require.NoError(t, err)
		for _, f := range attached {
			assert.Equal(t, sv.ProjectID, f.ProjectID, "a file of the preview's own")
			out = append(out, f.Path+" "+string(f.Content))
		}
		return out
	}
	volumes := func(sv meshdb.Service) map[string]uuid.UUID {
		var mounts []meshdb.VolumeMount
		require.NoError(t, w.db.Preload("Volume").Find(&mounts, "service_id = ?", sv.ID).Error)
		out := map[string]uuid.UUID{}
		for _, m := range mounts {
			assert.Equal(t, sv.ProjectID, m.Volume.ProjectID, "a volume of the preview's own")
			out[m.MountPath+" "+m.Volume.Name] = m.VolumeID
		}
		return out
	}

	p := w.push(t, "aaaaaaa1", meshdb.DeploymentSuccess)
	web, api := w.in(t, p.LevelID, "web"), w.in(t, p.LevelID, "api")
	assert.Equal(t, []string{"/etc/app.conf one"}, files(web))
	assert.Equal(t, []string{"/etc/app.conf one"}, files(api))
	var n int64
	w.db.Model(&meshdb.ConfigFile{}).Where("project_id = ?", *p.LevelID).Count(&n)
	assert.EqualValues(t, 1, n, "services that share a file share its copy")
	uploads := volumes(web)
	require.Contains(t, uploads, "/data uploads")
	var bc meshdb.BuildConfig
	require.NoError(t, w.db.First(&bc, "service_id = ?", web.ID).Error)
	assert.True(t, bc.WorkspaceBuild)

	// Changed in the preview alone, it stays, and there is nothing to build.
	require.NoError(t, w.db.Model(&web).Update("env_vars", meshdb.EncryptedString("A=mine")).Error)
	w.push(t, "bbbbbbb2", meshdb.DeploymentSuccess)
	web = w.in(t, p.LevelID, "web")
	assert.Equal(t, "A=mine", string(web.EnvVars))
	assert.Equal(t, "aaaaaaa", w.built(t, web))

	// Changed in the original, it is built whatever the push touched.
	require.NoError(t, w.db.Model(&w.web).Updates(map[string]any{"env_vars": meshdb.EncryptedString("A=theirs"), "replicas": 1, "start_command": "serve"}).Error)
	require.NoError(t, w.db.Model(&conf).Update("content", meshdb.EncryptedString("two")).Error)
	require.NoError(t, w.db.Model(&meshdb.ServicePort{}).Where("service_id = ?", web.ID).Update("node_port", 31234).Error)
	require.NoError(t, w.db.Model(&meshdb.ServicePort{}).Where("service_id = ?", w.web.ID).Update("name", "site").Error)
	mk(&meshdb.ServicePort{ServiceID: w.web.ID, Name: "metrics", Port: 9000})
	mount(w.web, "cache", "/cache")
	w.push(t, "ccccccc3", meshdb.DeploymentSuccess)
	web = w.in(t, p.LevelID, "web")
	assert.Equal(t, "A=theirs", string(web.EnvVars))
	assert.Equal(t, "serve", web.StartCommand)
	assert.Equal(t, "aaaaaaa ccccccc", w.built(t, web))
	assert.Equal(t, []string{"/etc/app.conf two"}, files(web))
	assert.Equal(t, []string{"/etc/app.conf two"}, files(api))
	now := volumes(web)
	assert.Len(t, now, 2)
	assert.Equal(t, uploads["/data uploads"], now["/data uploads"], "what the preview wrote is kept")
	var ports []meshdb.ServicePort
	require.NoError(t, w.db.Order("port").Find(&ports, "service_id = ?", web.ID).Error)
	require.Len(t, ports, 2)
	assert.Equal(t, "site", ports[0].Name)
	assert.Equal(t, 31234, ports[0].NodePort, "the port keeps the node port it was given")
	require.NoError(t, w.db.First(&bc, "service_id = ?", web.ID).Error)
	assert.Equal(t, "change", bc.Branch)
	assert.False(t, bc.AutoDeploy)

	// One deleted from the preview stays away; a new one comes, and one that
	// is gone goes.
	require.NoError(t, w.svcs.Workloads.Delete(ctx, web.ID))
	worker := meshdb.Service{ProjectID: w.prod, Name: "worker", Slug: "worker", Type: meshdb.ServiceTypeApplication}
	mk(&worker)
	copied := meshdb.BuildConfig{}
	require.NoError(t, w.db.First(&copied, "service_id = ?", w.web.ID).Error)
	mk(&meshdb.BuildConfig{ServiceID: worker.ID, Builder: "dockerfile", GitIntegrationID: copied.GitIntegrationID, GitRepo: "acme/shop", Branch: "main"})
	require.NoError(t, w.svcs.Workloads.Delete(ctx, w.api.ID))
	p = w.push(t, "ddddddd4", meshdb.DeploymentSuccess)
	require.Len(t, p.Services, 1)
	assert.Equal(t, "worker", p.Services[0].Name)
}

// What previews call of production, besides its databases, is named: what they
// borrow, and what has its address typed in. Its own address is no such thing,
// nor is a service the pull request brings itself.
func TestPreviewsNameTheProductionServicesTheyCall(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	calls := func() []string {
		t.Helper()
		names, err := w.svcs.Previews.ProductionServices(ctx, w.prod)
		require.NoError(t, err)
		return names
	}
	set := func(env string) {
		t.Helper()
		require.NoError(t, w.db.Model(&w.web).Update("env_vars", meshdb.EncryptedString(env)).Error)
	}
	w.usesDatabase(t, w.web, w.pg)
	require.NoError(t, w.svcs.VariableGroups.UpsertSystemGroup(ctx, &w.api, "shop"))
	w.usesDatabase(t, w.web, w.api)
	set("SELF=https://app.acme.test")
	assert.Empty(t, calls())

	set("API=http://api.shop:3000")
	assert.Equal(t, []string{"api"}, calls(), "typed, it is production's")

	set("")
	var other meshdb.Service
	require.NoError(t, w.db.First(&other, "name = ?", "other").Error)
	require.NoError(t, w.svcs.VariableGroups.UpsertSystemGroup(ctx, &other, "shop"))
	w.usesDatabase(t, w.web, other)
	assert.Equal(t, []string{"other"}, calls(), "borrowed: another repository's")

	_, err := w.svcs.Promotions.CopyToLevel(ctx, other.ID, w.staging)
	require.NoError(t, err)
	assert.Equal(t, []string{"other"}, calls(), "staging's copy does not run yet")
	own := w.in(t, &w.staging, "other")
	require.NoError(t, w.svcs.VariableGroups.UpsertSystemGroup(ctx, &own, "shop-staging"))
	assert.Empty(t, calls(), "staging has its own")
}

// Deleting a project takes its previews' comments off the pull requests, and
// so does deleting the level they copy.
func TestDeletingAProjectDeletesItsPreviewsComments(t *testing.T) {
	ctx := context.Background()
	for name, remove := range map[string]func(*previewWorld) error{
		"the project": func(w *previewWorld) error {
			if _, err := w.svcs.Promotions.DeleteLevel(ctx, w.staging); err != nil {
				return err
			}
			return w.svcs.Promotions.DeleteProject(ctx, w.prod)
		},
		"the level they copy": func(w *previewWorld) error {
			_, err := w.svcs.Promotions.DeleteLevel(ctx, w.staging)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPreviewWorld(t)
			removed := make(chan int64, 4)
			service.UseCommentsForTest(w.svcs, service.PullCommentsForTest{
				Put:    func(string, int, int64, string, string) (int64, time.Time, error) { return 77, time.Now(), nil },
				Remove: func(_ string, id int64) error { removed <- id; return nil },
			})
			base := w.staging
			if name == "the project" {
				base = w.prod
			}
			w.enable(t, service.PreviewSettingsInput{BaseLevelID: base})
			w.pulls = []service.PullRequest{pull(12, "aaaaaaa1")}
			w.sync(t)
			require.NoError(t, service.CommentForTest(w.svcs, w.prod))
			require.NoError(t, remove(w))
			select {
			case id := <-removed:
				assert.EqualValues(t, 77, id)
			case <-time.After(10 * time.Second):
				t.Fatal("the comment is still there")
			}
		})
	}
}
