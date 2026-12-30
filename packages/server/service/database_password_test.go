package service_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

// passwordWorld is a project with a database and everything that can hold its
// password, on a cluster whose rollouts finish at once.
type passwordWorld struct {
	gdb     *gorm.DB
	svcs    *service.Services
	org     db.Organization
	prod    db.Project
	pg      db.Service
	mu      sync.Mutex
	inside  string // the password the running database accepts
	refuse  bool
	scripts []string
}

const firstPassword = "0123456789abcdef01234567"

func newPasswordWorld(t *testing.T) *passwordWorld {
	w := &passwordWorld{gdb: newTestDB(t), inside: firstPassword}
	w.svcs = service.New(w.gdb, &config.Config{})
	client := fake.NewSimpleClientset()
	done := func(a ktesting.Action) (bool, runtime.Object, error) {
		if d, ok := a.(ktesting.CreateAction).GetObject().(*appsv1.Deployment); ok {
			d.Status = appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1, ReadyReplicas: 1}
		}
		return false, nil, nil
	}
	client.PrependReactor("create", "deployments", done)
	client.PrependReactor("update", "deployments", done)
	service.UseK8sForTest(w.svcs, client)
	service.UseDatabaseShellForTest(w.svcs, func(script string) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.scripts = append(w.scripts, script)
		_, after, changes := strings.Cut(script, "WITH PASSWORD '")
		if !changes {
			if !strings.Contains(script, "PGPASSWORD='"+w.inside+"'") {
				return errors.New("password authentication failed")
			}
			return nil
		}
		if w.refuse {
			return errors.New("no space left on device, password " + w.inside)
		}
		w.inside = after[:strings.Index(after, "'")]
		return nil
	})
	w.org = db.Organization{Name: "o", Slug: "o-" + uuid.NewString()[:8]}
	require.NoError(t, w.gdb.Create(&w.org).Error)
	w.prod = w.project(t, "shop", nil, 0)
	w.pg = w.database(t, w.prod, "pg", firstPassword)
	return w
}

func (w *passwordWorld) project(t *testing.T, slug string, parent *uuid.UUID, level int) db.Project {
	p := db.Project{OrganizationID: w.org.ID, Name: slug, Slug: slug + "-" + uuid.NewString()[:6], ParentProjectID: parent, EnvLevel: level}
	if level > 0 {
		p.EnvName = "staging"
	}
	require.NoError(t, w.gdb.Create(&p).Error)
	return p
}

func (w *passwordWorld) database(t *testing.T, p db.Project, name, pass string) db.Service {
	s := db.Service{ProjectID: p.ID, Name: name, Type: db.ServiceTypeDatabase, Status: db.ServiceRunning, Image: "postgres:17"}
	require.NoError(t, w.gdb.Create(&s).Error)
	require.NoError(t, w.gdb.Create(&db.DatabaseConfig{ServiceID: s.ID, Engine: db.DatabasePostgres, Version: "17", StorageGB: 1,
		Slug: name + "-1a2b3c", DBName: "shop", DBUser: "shop", DBPassword: db.EncryptedString(pass)}).Error)
	s.Project = p
	require.NoError(t, w.svcs.VariableGroups.UpsertSystemGroup(t.Context(), &s, p.Slug))
	return s
}

func (w *passwordWorld) app(t *testing.T, p db.Project, name, env string) db.Service {
	s := db.Service{ProjectID: p.ID, Name: name, Type: db.ServiceTypeApplication, Status: db.ServiceRunning, Image: "app:1", EnvVars: db.EncryptedString(env)}
	require.NoError(t, w.gdb.Create(&s).Error)
	require.NoError(t, w.gdb.Create(&db.Deployment{ServiceID: s.ID, Status: db.DeploymentSuccess, Image: "app:1"}).Error)
	return s
}

func (w *passwordWorld) env(t *testing.T, id uuid.UUID) string {
	var s db.Service
	require.NoError(t, w.gdb.First(&s, "id = ?", id).Error)
	return string(s.EnvVars)
}

func (w *passwordWorld) saved(t *testing.T) string {
	var dc db.DatabaseConfig
	require.NoError(t, w.gdb.First(&dc, "service_id = ?", w.pg.ID).Error)
	return string(dc.DBPassword)
}

func (w *passwordWorld) redeploys(t *testing.T, id uuid.UUID) int64 {
	var n int64
	require.NoError(t, w.gdb.Model(&db.Deployment{}).Where("service_id = ? AND source = ?", id, db.DeploySourceRedeploy).Count(&n).Error)
	return n
}

func holderNotes(hs []service.PasswordHolder) map[string]string {
	out := map[string]string{}
	for _, h := range hs {
		out[h.Kind+" "+h.Name+" "+h.Level] = h.Note
	}
	return out
}

func TestAPasswordChangeReachesEverythingThatUsesIt(t *testing.T) {
	w := newPasswordWorld(t)
	ctx := t.Context()
	const next = "Next-pass_word.1"
	url := "postgres://shop:" + firstPassword + "@pg:5432/shop"
	staging := w.project(t, "shop-staging", &w.prod.ID, 1)
	elsewhere := w.project(t, "blog", nil, 0)

	web := w.app(t, w.prod, "web", "DATABASE_URL="+url+"\nPORT=80")
	reader := w.app(t, w.prod, "reader", "DATABASE_URL=${PG_DB_URL}")
	grouped := w.app(t, w.prod, "grouped", "")
	filed := w.app(t, w.prod, "filed", "")
	other := w.app(t, w.prod, "other", "TOKEN=something-else")
	stopped := w.app(t, w.prod, "stopped", "DATABASE_URL="+url)
	require.NoError(t, w.gdb.Model(&stopped).Update("status", db.ServiceStopped).Error)
	borrower := w.app(t, staging, "web", "DATABASE_URL="+url)
	stranger := w.app(t, elsewhere, "web", "DATABASE_URL="+url)

	var published db.VariableGroup
	require.NoError(t, w.gdb.First(&published, "service_id = ?", w.pg.ID).Error)
	require.NoError(t, w.gdb.Create(&db.ServiceVariableGroup{ServiceID: reader.ID, GroupID: published.ID}).Error)
	mine := db.VariableGroup{ProjectID: w.prod.ID, Name: "mine", Items: []db.VariableGroupItem{{Key: "DB_PASSWORD", Value: firstPassword}}}
	require.NoError(t, w.gdb.Create(&mine).Error)
	require.NoError(t, w.gdb.Create(&db.ServiceVariableGroup{ServiceID: grouped.ID, GroupID: mine.ID}).Error)
	file := db.ConfigFile{ProjectID: w.prod.ID, Name: "app.ini", Path: "/app.ini", Content: "pass = " + firstPassword}
	require.NoError(t, w.gdb.Create(&file).Error)
	require.NoError(t, w.gdb.Create(&db.ServiceConfigFile{ServiceID: filed.ID, ConfigFileID: file.ID}).Error)
	job := db.Job{ProjectID: w.prod.ID, Name: "nightly", Image: "job:1", EnvVars: db.EncryptedString("DATABASE_URL=" + url)}
	require.NoError(t, w.gdb.Create(&job).Error)
	inline := db.Stack{ProjectID: w.prod.ID, Name: "inline", Spec: "services: {web: {environment: {P: " + firstPassword + "}}}", Variables: db.JSONObject{"db_password": firstPassword}}
	inGit := db.Stack{ProjectID: w.prod.ID, Name: "in-git", GitMode: db.StackGitModeFile, Spec: "services: {web: {environment: {P: " + firstPassword + "}}}"}
	require.NoError(t, w.gdb.Create(&inline).Error)
	require.NoError(t, w.gdb.Create(&inGit).Error)

	change, err := w.svcs.Deployments.ChangeDatabasePassword(ctx, w.pg.ID, next, nil)
	require.NoError(t, err)
	require.NotNil(t, change.Deployment)
	require.Equal(t, map[string]string{
		"service web production": "", "service reader production": "", "service grouped production": "", "service filed production": "",
		"service stopped production": "", "service web staging": "", "job nightly production": "",
	}, holderNotes(change.Uses.Updated))
	require.Contains(t, holderNotes(change.Uses.ByHand)["stack in-git production"], "Git")
	require.Len(t, change.Uses.ByHand, 1)

	var dep db.Deployment
	require.Eventually(t, func() bool {
		require.NoError(t, w.gdb.First(&dep, "id = ?", change.Deployment.ID).Error)
		return dep.Status != db.DeploymentDeploying
	}, 20*time.Second, 50*time.Millisecond)
	require.Equal(t, db.DeploymentSuccess, dep.Status, dep.Log)
	require.NotContains(t, dep.Log, next)
	require.NotContains(t, dep.Log, firstPassword)

	require.Equal(t, next, w.inside)
	require.Equal(t, next, w.saved(t))
	want := "DATABASE_URL=" + strings.ReplaceAll(url, firstPassword, next)
	require.Equal(t, want+"\nPORT=80", w.env(t, web.ID))
	require.Equal(t, want, w.env(t, stopped.ID))
	require.Equal(t, want, w.env(t, borrower.ID))
	require.Contains(t, w.env(t, stranger.ID), firstPassword, "another project is never written in")
	require.NoError(t, w.gdb.Preload("Items").First(&published, "id = ?", published.ID).Error)
	seen := false
	for _, it := range published.Items {
		require.NotContains(t, string(it.Value), firstPassword)
		seen = seen || strings.Contains(string(it.Value), next)
	}
	require.True(t, seen, "the published variables carry the new password")
	require.NoError(t, w.gdb.First(&file, "id = ?", file.ID).Error)
	require.Equal(t, "pass = "+next, string(file.Content))
	require.NoError(t, w.gdb.First(&job, "id = ?", job.ID).Error)
	require.Equal(t, want, string(job.EnvVars))
	require.NoError(t, w.gdb.First(&inline, "id = ?", inline.ID).Error)
	require.Equal(t, next, inline.Variables["db_password"])
	require.NotContains(t, inline.Spec, firstPassword)
	require.NoError(t, w.gdb.First(&inGit, "id = ?", inGit.ID).Error)
	require.Contains(t, inGit.Spec, firstPassword)

	for _, s := range []db.Service{web, reader, grouped, filed, borrower} {
		require.EqualValues(t, 1, w.redeploys(t, s.ID), s.Name)
	}
	for _, s := range []db.Service{other, stopped, stranger} {
		require.Zero(t, w.redeploys(t, s.ID), s.Name)
	}
}

// The right to change a database is not the right to write in the apps beside
// it: they keep what they have, and are named.
func TestAPasswordChangeWritesOnlyWhereTheCallerMay(t *testing.T) {
	w := newPasswordWorld(t)
	web := w.app(t, w.prod, "web", "DB_PASSWORD="+firstPassword)
	change, err := w.svcs.Deployments.ChangeDatabasePassword(t.Context(), w.pg.ID, "", func(string, uuid.UUID, uuid.UUID) bool { return false })
	require.NoError(t, err)
	require.Equal(t, "DB_PASSWORD="+firstPassword, w.env(t, web.ID))
	require.Empty(t, change.Uses.Updated)
	require.Contains(t, holderNotes(change.Uses.ByHand)["service web production"], "may not edit")
	require.Regexp(t, "^[0-9a-f]{32}$", w.saved(t))
	w.settle(t, change)
}

func (w *passwordWorld) settle(t *testing.T, c *service.DatabasePasswordChange) {
	require.Eventually(t, func() bool {
		var d db.Deployment
		require.NoError(t, w.gdb.First(&d, "id = ?", c.Deployment.ID).Error)
		return d.Status != db.DeploymentDeploying
	}, 20*time.Second, 50*time.Millisecond)
}

func TestARefusedPasswordChangeChangesNothing(t *testing.T) {
	w := newPasswordWorld(t)
	ctx := t.Context()
	web := w.app(t, w.prod, "web", "DB_PASSWORD="+firstPassword)
	untouched := func(why string) {
		t.Helper()
		require.Equal(t, firstPassword, w.saved(t), why)
		require.Equal(t, firstPassword, w.inside, why)
		require.Equal(t, "DB_PASSWORD="+firstPassword, w.env(t, web.ID), why)
	}

	w.refuse = true
	_, err := w.svcs.Deployments.ChangeDatabasePassword(ctx, w.pg.ID, "Next-pass_word.1", nil)
	require.ErrorContains(t, err, "nothing was changed")
	require.NotContains(t, err.Error(), firstPassword)
	untouched("the database refused")
	var n int64
	require.NoError(t, w.gdb.Model(&db.Deployment{}).Where("service_id = ?", w.pg.ID).Count(&n).Error)
	require.Zero(t, n)
	w.refuse = false

	for _, bad := range []string{"short", "has a space in it", "quote'quote'quote", "-starts-with-dash", "at@sign@at@sign", strings.Repeat("a", 129), "new\nline\nnew\nline"} {
		_, err = w.svcs.Deployments.ChangeDatabasePassword(ctx, w.pg.ID, bad, nil)
		require.ErrorIs(t, err, service.ErrPasswordFormat, bad)
	}
	_, err = w.svcs.Deployments.ChangeDatabasePassword(ctx, w.pg.ID, firstPassword, nil)
	require.ErrorIs(t, err, service.ErrSamePassword)
	_, err = w.svcs.Deployments.ChangeDatabasePassword(ctx, web.ID, "", nil)
	require.ErrorIs(t, err, service.ErrNotADatabase)

	busy := db.Deployment{ServiceID: w.pg.ID, Status: db.DeploymentDeploying}
	require.NoError(t, w.gdb.Create(&busy).Error)
	_, err = w.svcs.Deployments.ChangeDatabasePassword(ctx, w.pg.ID, "", nil)
	require.ErrorIs(t, err, service.ErrDatabaseBusy)
	require.NoError(t, w.gdb.Delete(&busy).Error)

	require.NoError(t, w.gdb.Model(&w.pg).Update("status", db.ServiceStopped).Error)
	_, err = w.svcs.Deployments.ChangeDatabasePassword(ctx, w.pg.ID, "", nil)
	require.ErrorIs(t, err, service.ErrDatabaseNotRunning)
	untouched("refused before it began")
}

// A stopped Redis has its password in its settings alone, so it changes there.
func TestAStoppedRedisTakesItsPasswordAtItsNextStart(t *testing.T) {
	w := newPasswordWorld(t)
	require.NoError(t, w.gdb.Model(&w.pg).Update("status", db.ServiceStopped).Error)
	require.NoError(t, w.gdb.Model(&db.DatabaseConfig{}).Where("service_id = ?", w.pg.ID).Update("engine", db.DatabaseRedis).Error)
	change, err := w.svcs.Deployments.ChangeDatabasePassword(t.Context(), w.pg.ID, "Next-pass_word.1", nil)
	require.NoError(t, err)
	require.Nil(t, change.Deployment)
	require.Empty(t, w.scripts)
	require.Equal(t, "Next-pass_word.1", w.saved(t))
}
