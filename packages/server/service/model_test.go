package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const (
	modelCommit = "af6d057c9b0ec4071d4c49c80e3539258798b609"
	bigSum      = "a7933ea5330113b01c9b60351d8f4c33003f145d8470ac5f0e52ee2effe25c60"
	smallSum    = "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4"
)

// modelWorld is a project with an app, two machines, and downloads that end
// the way the test says.
type modelWorld struct {
	gdb     *gorm.DB
	svcs    *service.Services
	client  *fake.Clientset
	org     db.Organization
	prod    db.Project
	a, b    db.Node
	mu      sync.Mutex
	hold    bool              // downloads go on without ending
	says    map[string]string // what a file's download brings, by path
	failure string
	jobs    int
}

func newModelWorld(t *testing.T) *modelWorld {
	w := &modelWorld{gdb: newTestDB(t), says: map[string]string{"big.onnx": bigSum, "small.json": smallSum}}
	hub := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/models/old/name/"):
			http.Redirect(rw, r, "/api/models/fal/AuraFace-v1/revision/main?blobs=true", http.StatusTemporaryRedirect)
		case strings.HasPrefix(r.URL.Path, "/api/models/evil/out/"):
			http.Redirect(rw, r, "/elsewhere", http.StatusTemporaryRedirect)
		case strings.HasPrefix(r.URL.Path, "/api/models/fal/AuraFace-v1/revision/"):
			sha := modelCommit
			if strings.HasSuffix(r.URL.Path, "/next") || strings.HasSuffix(r.URL.Path, strings.Repeat("b", 40)) {
				sha = strings.Repeat("b", 40)
			}
			fmt.Fprintf(rw, `{"id":"fal/AuraFace-v1","sha":%q,"gated":false,"cardData":{"license":"apache-2.0"},"siblings":[
				{"rfilename":"big.onnx","size":260694151,"lfs":{"sha256":%q,"size":260694151}},
				{"rfilename":"small.json","size":12}]}`, sha, bigSum)
		case r.URL.Path == "/api/whoami-v2" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer hf_"):
			fmt.Fprint(rw, `{"name":"someone"}`)
		case strings.HasPrefix(r.URL.Path, "/meta/gated/resolve/") && r.Header.Get("Authorization") == "Bearer hf_accepted":
			http.Redirect(rw, r, "https://elsewhere.example/x", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/api/models/meta/gated/"):
			fmt.Fprintf(rw, `{"id":"meta/gated","sha":%q,"gated":"manual","siblings":[{"rfilename":"x","size":1}]}`, modelCommit)
		default:
			rw.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(hub.Close)

	w.svcs = service.New(w.gdb, &config.Config{})
	w.client = fake.NewSimpleClientset(clusterNode("a", "100.64.0.1", "4", "8Gi"), clusterNode("b", "100.64.0.2", "4", "32Gi"))
	rolled := func(a ktesting.Action) (bool, runtime.Object, error) {
		if d, ok := a.(ktesting.CreateAction).GetObject().(*appsv1.Deployment); ok {
			d.Status = appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1, ReadyReplicas: 1}
		}
		return false, nil, nil
	}
	w.client.PrependReactor("create", "deployments", rolled)
	w.client.PrependReactor("update", "deployments", rolled)
	w.client.PrependReactor("create", "jobs", func(a ktesting.Action) (bool, runtime.Object, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.jobs++
		return false, nil, nil
	})
	w.client.PrependReactor("get", "jobs", func(a ktesting.Action) (bool, runtime.Object, error) {
		g := a.(ktesting.GetAction)
		o, err := w.client.Tracker().Get(a.GetResource(), g.GetNamespace(), g.GetName())
		if err != nil {
			return false, nil, nil
		}
		job := o.(*batchv1.Job).DeepCopy()
		job.CreationTimestamp = metav1.Now()
		w.mu.Lock()
		defer w.mu.Unlock()
		switch {
		case w.hold:
		case w.failure != "":
			job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}
		default:
			job.Status.Succeeded = 1
		}
		return true, job, nil
	})
	service.UseK8sForTest(w.svcs, w.client)
	service.UseModelsForTest(w.svcs, w.client, service.ModelsForTest{Hub: hub.URL, Log: w.log})

	w.org = db.Organization{Name: "o", Slug: "o-" + uuid.NewString()[:8]}
	require.NoError(t, w.gdb.Create(&w.org).Error)
	w.a = db.Node{OrganizationID: w.org.ID, Name: "a", TailscaleIP: "100.64.0.1", Status: db.NodeOnline, MeshRole: db.MeshRoleWorkload}
	w.b = db.Node{OrganizationID: w.org.ID, Name: "b", TailscaleIP: "100.64.0.2", Status: db.NodeOnline, MeshRole: db.MeshRoleWorkload}
	require.NoError(t, w.gdb.Create(&w.a).Error)
	require.NoError(t, w.gdb.Create(&w.b).Error)
	w.prod = w.level(t, "shop", nil, 0)
	return w
}

// log is what the fetcher would say, from what the job's secret asked for.
func (w *modelWorld) log(namespace, job string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failure != "" {
		return "progress 1 2\nerror " + w.failure
	}
	if w.hold {
		return "progress 130000000 260694163"
	}
	secret, err := w.client.CoreV1().Secrets(namespace).Get(context.Background(), job, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	var spec struct {
		Files []map[string]any `json:"files"`
	}
	_ = json.Unmarshal([]byte(secret.StringData["spec"]), &spec)
	for _, f := range spec.Files {
		f["sha256"] = w.says[f["path"].(string)]
		if f["size"].(float64) == 0 {
			f["size"] = 7
		}
		delete(f, "url")
	}
	b, _ := json.Marshal(spec.Files)
	return "result " + string(b)
}

func (w *modelWorld) set(f func()) { w.mu.Lock(); f(); w.mu.Unlock() }

func (w *modelWorld) level(t *testing.T, name string, parent *uuid.UUID, level int) db.Project {
	p := db.Project{OrganizationID: w.org.ID, Name: name, Slug: name + "-" + uuid.NewString()[:8], ParentProjectID: parent, EnvLevel: level}
	if level > 0 {
		p.EnvName = name
	}
	require.NoError(t, w.gdb.Create(&p).Error)
	return p
}

func (w *modelWorld) app(t *testing.T, p db.Project, name string) db.Service {
	s := db.Service{ProjectID: p.ID, Name: name, Slug: name + "-1", Type: db.ServiceTypeApplication, Status: db.ServiceStopped, Image: "app:1", Replicas: 1}
	require.NoError(t, w.gdb.Create(&s).Error)
	return s
}

func auraface() service.ModelInput {
	return service.ModelInput{Name: "auraface", Source: db.ModelHuggingFace, Repo: "fal/AuraFace-v1",
		Files: []service.ModelFileInput{{Path: "big.onnx"}, {Path: "small.json"}}}
}

func (w *modelWorld) model(t *testing.T, p db.Project) *db.Model {
	m, err := w.svcs.Models.Create(t.Context(), p.ID, auraface())
	require.NoError(t, err)
	return m
}

// deploy deploys svc and waits for how it ends.
func (w *modelWorld) deploy(t *testing.T, svc db.Service) db.Deployment {
	d, err := w.svcs.Deployments.Trigger(t.Context(), service.TriggerInput{ServiceID: svc.ID})
	require.NoError(t, err)
	end := w.ended(t, d.ID)
	// The service follows its deployment a moment later.
	require.Eventually(t, func() bool {
		var s db.Service
		return w.gdb.First(&s, "id = ?", svc.ID).Error == nil && s.Status != db.ServiceDeploying && s.Status != db.ServiceStopped
	}, 5*time.Second, 5*time.Millisecond)
	return end
}

func (w *modelWorld) ended(t *testing.T, id uuid.UUID) db.Deployment {
	var d db.Deployment
	require.Eventually(t, func() bool {
		return w.gdb.First(&d, "id = ?", id).Error == nil && (d.Status == db.DeploymentSuccess || d.Status == db.DeploymentFailed)
	}, 15*time.Second, 10*time.Millisecond)
	return d
}

func (w *modelWorld) copies(t *testing.T) []db.ModelCopy {
	var c []db.ModelCopy
	require.NoError(t, w.gdb.Order("created_at").Find(&c).Error)
	return c
}

func (w *modelWorld) workload(t *testing.T, p db.Project, s db.Service) *appsv1.Deployment {
	d, err := w.client.AppsV1().Deployments(p.Slug).Get(t.Context(), s.Slug, metav1.GetOptions{})
	require.NoError(t, err)
	return d
}

// A deploy has the files on one machine, checked, before it starts the app,
// and mounts them read-only without giving up the rolling update.
func TestADeployBringsTheModelFirst(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	require.Equal(t, modelCommit, m.Revision)
	require.Equal(t, 1, m.StorageGB)
	app := w.app(t, w.prod, "face")
	_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)

	d := w.deploy(t, app)
	require.Equal(t, db.DeploymentSuccess, d.Status, d.Log)
	require.Contains(t, d.Log, "Downloading auraface to b", "the machine with the most memory free")
	require.Contains(t, d.Log, "Downloaded auraface, 248 MB, and checked it")
	require.Contains(t, d.Log, "Deployment applied")
	require.Contains(t, d.Models, modelCommit)

	c := w.copies(t)
	require.Len(t, c, 1)
	require.Equal(t, db.ModelReady, c[0].Status)
	require.Equal(t, w.b.ID, c[0].NodeID)
	dep := w.workload(t, w.prod, app)
	require.Equal(t, appsv1.RollingUpdateDeploymentStrategyType, dep.Spec.Strategy.Type)
	mount := dep.Spec.Template.Spec.Containers[0].VolumeMounts[0]
	require.Equal(t, "/models/auraface", mount.MountPath)
	require.True(t, mount.ReadOnly)
	require.Equal(t, c[0].ClaimName, dep.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
	claim, err := w.client.CoreV1().PersistentVolumeClaims(w.prod.Slug).Get(t.Context(), c[0].ClaimName, metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "b", claim.Annotations["volume.kubernetes.io/selected-node"])

	// The small file had no checksum to go by: the first download's is kept.
	got, err := w.svcs.Models.Get(t.Context(), w.prod.ID, m.ID)
	require.NoError(t, err)
	require.Equal(t, []string{db.ChecksumPublisher, db.ChecksumFirst}, []string{got.Files[0].CheckedAgainst, got.Files[1].CheckedAgainst})
	require.Equal(t, smallSum, got.Files[1].SHA256)

	// Its job and secret are gone, and a second deploy downloads nothing.
	left, err := w.client.BatchV1().Jobs(w.prod.Slug).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, left.Items)
	require.Equal(t, db.DeploymentSuccess, w.deploy(t, app).Status)
	require.Equal(t, 1, w.jobs)
}

func TestTheDownloadHasNoRightsOfItsOwn(t *testing.T) {
	w := newModelWorld(t)
	w.hold = true
	m := w.model(t, w.prod)
	_, err := w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.a.ID)
	require.NoError(t, err)
	jobs, err := w.client.BatchV1().Jobs(w.prod.Slug).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, jobs.Items, 1)
	pod := jobs.Items[0].Spec.Template.Spec
	require.Equal(t, "a", pod.NodeName)
	require.False(t, *pod.AutomountServiceAccountToken)
	require.True(t, *pod.SecurityContext.RunAsNonRoot)
	require.False(t, *pod.Containers[0].SecurityContext.AllowPrivilegeEscalation)
	require.Nil(t, pod.Volumes[0].HostPath)

	service.ReconcileModelsForTest(w.svcs)
	require.Equal(t, int64(130000000), w.copies(t)[0].BytesDone)
	// Nobody waits for it, and it is followed to its end all the same.
	w.set(func() { w.hold = false })
	service.ReconcileModelsForTest(w.svcs)
	require.Equal(t, db.ModelReady, w.copies(t)[0].Status)
}

// A download that fails fails the deploy with its reason, leaves what runs
// alone, and is tried again by the next one.
func TestAFailedDownloadFailsTheDeploy(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	app := w.app(t, w.prod, "face")
	require.Equal(t, db.DeploymentSuccess, w.deploy(t, app).Status)
	_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "/srv/model")
	require.NoError(t, err)

	w.set(func() { w.failure = "big.onnx: the source answered 503" })
	d := w.deploy(t, app)
	require.Equal(t, db.DeploymentFailed, d.Status)
	require.Contains(t, d.Log, "model auraface: big.onnx: the source answered 503")
	require.Empty(t, w.workload(t, w.prod, app).Spec.Template.Spec.Volumes)
	var now db.Service
	require.NoError(t, w.gdb.First(&now, "id = ?", app.ID).Error)
	require.Equal(t, db.ServiceRunning, now.Status)

	w.set(func() { w.failure = "" })
	require.Equal(t, db.DeploymentSuccess, w.deploy(t, app).Status)
	require.Equal(t, 2, w.jobs)
	require.Len(t, w.copies(t), 1)
}

// The first download decides what a file without a checksum is.
func TestASourceThatChangedAFileIsRefused(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	_, err := w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.a.ID)
	require.NoError(t, err)
	service.ReconcileModelsForTest(w.svcs)
	w.set(func() { w.says["small.json"] = strings.Repeat("0", 64) })
	_, err = w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.b.ID)
	require.NoError(t, err)
	service.ReconcileModelsForTest(w.svcs)
	c := w.copies(t)
	require.Equal(t, []string{db.ModelReady, db.ModelFailed}, []string{c[0].Status, c[1].Status})
	require.Contains(t, c[1].Message, "small.json")
}

func (w *modelWorld) waiting(t *testing.T, id uuid.UUID) {
	require.Eventually(t, func() bool {
		var d db.Deployment
		return w.gdb.First(&d, "id = ?", id).Error == nil && strings.Contains(d.Log, "Downloading auraface: ")
	}, 10*time.Second, 10*time.Millisecond)
}

// A deploy cancelled, or overtaken, while it waits never starts anything.
func TestAWaitingDeployCanBeCancelledOrReplaced(t *testing.T) {
	w := newModelWorld(t)
	w.hold = true
	m := w.model(t, w.prod)
	app := w.app(t, w.prod, "face")
	_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)
	trigger := func() uuid.UUID {
		d, err := w.svcs.Deployments.Trigger(t.Context(), service.TriggerInput{ServiceID: app.ID})
		require.NoError(t, err)
		w.waiting(t, d.ID)
		return d.ID
	}
	first := trigger()
	require.NoError(t, w.svcs.Deployments.Cancel(t.Context(), first))
	require.Eventually(t, func() bool {
		var s db.Service
		return w.gdb.First(&s, "id = ?", app.ID).Error == nil && s.Status == db.ServiceFailed
	}, 5*time.Second, 10*time.Millisecond, "it does not stay deploying")
	require.Equal(t, "Cancelled by user.", w.ended(t, first).Log)

	second, third := trigger(), trigger()
	require.Contains(t, w.ended(t, second).Log, "A newer deploy replaced this one")
	w.set(func() { w.hold = false })
	require.Equal(t, db.DeploymentSuccess, w.ended(t, third).Status)
	require.Equal(t, 1, w.jobs, "one download serves them all")
}

// An API that restarts while a deploy waits goes on waiting.
func TestARestartGoesOnWaitingForTheModel(t *testing.T) {
	w := newModelWorld(t)
	w.hold = true
	m := w.model(t, w.prod)
	app := w.app(t, w.prod, "face")
	_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)
	d := db.Deployment{ServiceID: app.ID, Status: db.DeploymentDeploying, Image: "app:1", Log: "Building\n"}
	require.NoError(t, w.gdb.Create(&d).Error)
	w.svcs.Deployments.ResumeInFlight(t.Context())
	w.waiting(t, d.ID)
	w.set(func() { w.hold = false })
	got := w.ended(t, d.ID)
	require.Equal(t, db.DeploymentSuccess, got.Status, got.Log)
	require.Contains(t, got.Log, "waiting for its models again")
}

// Changing the revision downloads a new copy beside the old one, which goes
// once nothing has read it for a week.
func TestANewRevisionIsACopyOfItsOwn(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	app := w.app(t, w.prod, "face")
	_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)
	require.Equal(t, db.DeploymentSuccess, w.deploy(t, app).Status)

	in := auraface()
	in.Revision = "next"
	_, err = w.svcs.Models.Update(t.Context(), w.prod.ID, m.ID, in)
	require.NoError(t, err)
	old := w.copies(t)[0]
	require.Equal(t, old.ClaimName, w.workload(t, w.prod, app).Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName, "what runs is left alone")

	require.Equal(t, db.DeploymentSuccess, w.deploy(t, app).Status)
	c := w.copies(t)
	require.Len(t, c, 2)
	require.Equal(t, c[1].ClaimName, w.workload(t, w.prod, app).Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)

	// A pod still reading the old one keeps it, however long ago it started.
	pod := appPod(w.prod.Slug, app.Slug, "old", "b", "1", "1Gi", old.ClaimName)
	_, err = w.client.CoreV1().Pods(w.prod.Slug).Create(t.Context(), pod, metav1.CreateOptions{})
	require.NoError(t, err)
	later := time.Now().Add(8 * 24 * time.Hour)
	require.NoError(t, service.TidyModelsForTest(w.svcs, later))
	c = w.copies(t)
	require.Len(t, c, 1)
	require.Equal(t, old.ID, c[0].ID)
	require.NoError(t, w.client.CoreV1().Pods(w.prod.Slug).Delete(t.Context(), "old", metav1.DeleteOptions{}))
	require.NoError(t, service.TidyModelsForTest(w.svcs, later.Add(30*time.Minute)))
	require.Len(t, w.copies(t), 1)
	require.NoError(t, service.TidyModelsForTest(w.svcs, later.Add(2*time.Hour)))
	require.Empty(t, w.copies(t))
	claims, err := w.client.CoreV1().PersistentVolumeClaims(w.prod.Slug).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Empty(t, claims.Items)
}

// Applying a running service again mounts its models, and has a deployment
// download them when they are not there.
func TestReapplyKeepsTheModels(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	app := w.app(t, w.prod, "face")
	_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)
	require.Equal(t, db.DeploymentSuccess, w.deploy(t, app).Status)
	require.NoError(t, w.svcs.Deployments.ReapplyService(t.Context(), app.ID))
	require.Len(t, w.workload(t, w.prod, app).Spec.Template.Spec.Volumes, 1)

	require.NoError(t, w.client.CoreV1().PersistentVolumeClaims(w.prod.Slug).Delete(t.Context(), w.copies(t)[0].ClaimName, metav1.DeleteOptions{}))
	require.NoError(t, w.svcs.Deployments.ReapplyService(t.Context(), app.ID))
	list, err := w.svcs.Deployments.List(t.Context(), app.ID)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, db.DeploymentSuccess, w.ended(t, list[0].ID).Status)
	require.Equal(t, 2, w.jobs)
}

// Where the service runs follows its pin, then its volumes, then the files.
func TestWhereAServiceWithAModelRuns(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	_, err := w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.a.ID)
	require.NoError(t, err)
	service.ReconcileModelsForTest(w.svcs)
	app := w.app(t, w.prod, "face")
	_, err = w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)
	require.Contains(t, w.deploy(t, app).Log, "Model auraface is on a", "a has the files, though b has more room")
	require.Equal(t, 1, w.jobs)

	require.NoError(t, w.gdb.Model(&app).Update("node_id", w.b.ID).Error)
	require.Contains(t, w.deploy(t, app).Log, "Downloading auraface to b")
	require.NoError(t, w.gdb.Model(&w.b).Update("status", db.NodeOffline).Error)
	d := w.deploy(t, app)
	require.Equal(t, db.DeploymentFailed, d.Status)
	require.Contains(t, d.Log, "b, which the service is pinned to, is not online")
}

// Levels use models from above, never from below, and a promoted service
// brings what it needs with it.
func TestModelsAcrossLevels(t *testing.T) {
	w := newModelWorld(t)
	staging := w.level(t, "staging", &w.prod.ID, 1)
	dev := w.level(t, "dev", &w.prod.ID, 2)
	above, below := w.model(t, w.prod), w.model(t, dev)
	stagingApp, prodApp := w.app(t, staging, "face"), w.app(t, w.prod, "face")

	_, err := w.svcs.Models.Attach(t.Context(), stagingApp.ID, above.ID, "")
	require.NoError(t, err)
	_, err = w.svcs.Models.Attach(t.Context(), prodApp.ID, below.ID, "")
	require.ErrorContains(t, err, "not found")
	_, err = w.svcs.Models.Attach(t.Context(), stagingApp.ID, below.ID, "/other")
	require.ErrorContains(t, err, "not found")
	list, err := w.svcs.Models.List(t.Context(), staging.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.True(t, list[0].Inherited)
	require.Equal(t, "production", list[0].LevelName)

	// Its copy is the level's own: storage does not cross namespaces.
	require.Equal(t, db.DeploymentSuccess, w.deploy(t, stagingApp).Status)
	require.Equal(t, staging.ID, w.copies(t)[0].ProjectID)
	require.ErrorContains(t, w.svcs.Models.Delete(t.Context(), w.prod.ID, above.ID), "face in staging")

	// dev uses staging's own model: staging cannot go before that ends.
	mine, err := w.svcs.Models.Create(t.Context(), staging.ID, func() service.ModelInput { in := auraface(); in.Name = "mine"; return in }())
	require.NoError(t, err)
	devApp := w.app(t, dev, "try")
	_, err = w.svcs.Models.Attach(t.Context(), devApp.ID, mine.ID, "")
	require.NoError(t, err)
	_, err = w.svcs.Promotions.DeleteLevel(t.Context(), staging.ID)
	require.ErrorContains(t, err, "the model mine belongs to this level and try in dev uses it")
}

func TestWhatAModelMayBe(t *testing.T) {
	w := newModelWorld(t)
	file := func(path, url string) service.ModelInput {
		return service.ModelInput{Name: "m", Source: db.ModelURL, Files: []service.ModelFileInput{{Path: path, URL: url}}}
	}
	hf := func(repo, path string) service.ModelInput {
		return service.ModelInput{Name: "m", Source: db.ModelHuggingFace, Repo: repo, Files: []service.ModelFileInput{{Path: path}}}
	}
	named := file("a", "https://example.com/a")
	named.Name = "Big Model"
	small := auraface()
	small.Files[0].SHA256 = strings.Repeat("1", 64)
	for why, in := range map[string]service.ModelInput{
		"small letters":         named,
		"must start with https": file("a", "http://example.com/a"),
		"a name or a password":  file("a", "https://me:pw@example.com/a"),
		"not a path inside":     file("../../etc/passwd", "https://example.com/a"),
		"keeps for itself":      file("a.partial", "https://example.com/a"),
		"has no other.onnx":     hf("fal/AuraFace-v1", "other.onnx"),
		"not a Hugging Face":    hf("../../api/whoami", "x"),
		"terms have to be":      hf("meta/gated", "x"),
		"does not exist":        hf("no/such", "x"),
		"could not be reached":  hf("evil/out", "x"),
		"lists another SHA-256": small,
		"at least one file":     {Name: "m", Source: db.ModelURL},
		"comes from a Hugging":  {Name: "m", Source: "ftp", Files: []service.ModelFileInput{{Path: "a"}}},
	} {
		_, err := w.svcs.Models.Create(t.Context(), w.prod.ID, in)
		require.ErrorContains(t, err, why)
	}
	m, err := w.svcs.Models.Create(t.Context(), w.prod.ID, hf("old/name", "big.onnx"))
	require.NoError(t, err)
	require.Equal(t, "fal/AuraFace-v1", m.Repo, "a renamed repository is known by its new name")
	_, err = w.svcs.Models.Create(t.Context(), w.prod.ID, hf("fal/AuraFace-v1", "big.onnx"))
	require.ErrorContains(t, err, "already has a model named m")
}

func TestWhereAModelMayBeMounted(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	app := w.app(t, w.prod, "face")
	vol := db.Volume{ProjectID: w.prod.ID, Name: "v", Slug: "v-1"}
	require.NoError(t, w.gdb.Create(&vol).Error)
	require.NoError(t, w.gdb.Create(&db.VolumeMount{VolumeID: vol.ID, ServiceID: app.ID, MountPath: "/data"}).Error)
	cf := db.ConfigFile{ProjectID: w.prod.ID, Name: "c", Path: "/srv/app/config.json"}
	require.NoError(t, w.gdb.Create(&cf).Error)
	require.NoError(t, w.gdb.Create(&db.ServiceConfigFile{ServiceID: app.ID, ConfigFileID: cf.ID}).Error)
	for path, why := range map[string]string{
		"models": "full path", "/": "full path", "/models/": "full path", "/a/../b": "full path", "/etc/x": "belongs to the system",
		"/data/models": "a volume is mounted", "/srv": "config file",
	} {
		_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, path)
		require.ErrorContains(t, err, why, path)
	}
	other := db.Volume{ProjectID: w.prod.ID, Name: "o", Slug: "o-1"}
	require.NoError(t, w.gdb.Create(&other).Error)
	conf := db.ConfigFile{ProjectID: w.prod.ID, Name: "d", Path: "/models/auraface/labels.json"}
	require.NoError(t, w.gdb.Create(&conf).Error)
	defer func() {
		// The other way round is refused too, and only while it meets.
		_, err := w.svcs.Volumes.Attach(t.Context(), other.ID, app.ID, "/models")
		require.NoError(t, err)
		require.NoError(t, w.svcs.ConfigFiles.Attach(t.Context(), conf.ID, app.ID))
	}()
	for _, path := range []string{"/database", "/models/auraface"} {
		_, err := w.svcs.Models.Attach(t.Context(), app.ID, m.ID, path)
		require.NoError(t, err)
	}
	list, err := w.svcs.Models.ForService(t.Context(), app.ID)
	require.NoError(t, err)
	require.Len(t, list, 1, "attaching again moves it")
	require.Equal(t, "/models/auraface", list[0].MountPath)
	_, err = w.svcs.Volumes.Attach(t.Context(), other.ID, app.ID, "/models")
	require.ErrorContains(t, err, "a model is mounted at /models/auraface")
	require.ErrorContains(t, w.svcs.ConfigFiles.Attach(t.Context(), conf.ID, app.ID), "a model is mounted at")
	_, err = w.svcs.ConfigFiles.Update(t.Context(), cf.ID, service.CreateConfigFileInput{Name: "c", Path: "/models/auraface/c.json", Content: "x"})
	require.ErrorContains(t, err, "a model is mounted at")
	require.NoError(t, w.svcs.Models.Detach(t.Context(), app.ID, m.ID))
	require.NoError(t, w.svcs.Models.Delete(t.Context(), w.prod.ID, m.ID))
}

// Checking hashes what is there again, through the fetcher.
func TestCheckingAModelReadsItsFilesAgain(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	_, err := w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.a.ID)
	require.NoError(t, err)
	service.ReconcileModelsForTest(w.svcs)
	w.set(func() { w.hold = true })
	n, err := w.svcs.Models.Check(t.Context(), w.prod.ID, m.ID)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	secrets, err := w.client.CoreV1().Secrets(w.prod.Slug).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, secrets.Items, 1)
	require.Contains(t, secrets.Items[0].StringData["spec"], `"recheck":true`)
}

// A deploy says before it starts that there is no memory for it, and goes on.
// A machine the app does not fit on is not chosen for having the files.
func TestMemoryIsLookedAtBeforeADeploy(t *testing.T) {
	w := newModelWorld(t)
	m := w.model(t, w.prod)
	_, err := w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.a.ID)
	require.NoError(t, err)
	service.ReconcileModelsForTest(w.svcs)
	app := w.app(t, w.prod, "face")
	_, err = w.svcs.Models.Attach(t.Context(), app.ID, m.ID, "")
	require.NoError(t, err)

	require.NoError(t, w.gdb.Model(&app).Updates(map[string]any{"memory_request": "10Gi", "memory_limit": "12Gi"}).Error)
	require.Contains(t, w.deploy(t, app).Log, "Downloading auraface to b", "a has the files but not the memory")

	require.NoError(t, w.gdb.Model(&app).Update("node_id", w.a.ID).Error)
	d := w.deploy(t, app)
	require.Contains(t, d.Log, "Note: It asks for")
	require.Equal(t, db.DeploymentSuccess, d.Status, "a note blocks nothing")

	require.NoError(t, w.gdb.First(&app, "id = ?", app.ID).Error)
	notes, err := w.svcs.Placement.MemoryNotes(t.Context(), &app, "")
	require.NoError(t, err)
	require.Len(t, notes, 1)
	require.Equal(t, service.MemoryNoRoom, notes[0].Kind)
	require.Contains(t, notes[0].Message, "a, where it has to run")
}

// A gated repository is read with a saved token its account may read it with.
// The token goes to the download and is in nothing that comes back.
func TestAGatedModelNeedsATokenThatOpensIt(t *testing.T) {
	w := newModelWorld(t)
	staging := w.level(t, "staging", &w.prod.ID, 1)
	gated := service.ModelInput{Name: "gated", Source: db.ModelHuggingFace, Repo: "meta/gated", Files: []service.ModelFileInput{{Path: "x"}}}
	_, err := w.svcs.Models.Create(t.Context(), w.prod.ID, gated)
	require.ErrorContains(t, err, "without a token")

	_, err = w.svcs.Models.AddToken(t.Context(), w.prod.ID, "bad", "nonsense", false)
	require.ErrorContains(t, err, "does not accept this token")
	refused, err := w.svcs.Models.AddToken(t.Context(), w.prod.ID, "refused", "hf_refused", false)
	require.NoError(t, err)
	require.Equal(t, "someone", refused.Account)
	gated.CredentialID = &refused.ID
	_, err = w.svcs.Models.Create(t.Context(), w.prod.ID, gated)
	require.ErrorContains(t, err, "this token does not open the repository")

	// Saved in a level, it is the project's.
	good, err := w.svcs.Models.AddToken(t.Context(), staging.ID, "good", "hf_accepted", false)
	require.NoError(t, err)
	require.Equal(t, w.prod.ID, *good.ProjectID)
	_, err = w.svcs.Models.AddToken(t.Context(), w.prod.ID, "good", "hf_accepted", false)
	require.ErrorContains(t, err, "already a token named good")
	gated.CredentialID = &good.ID
	m, err := w.svcs.Models.Create(t.Context(), w.prod.ID, gated)
	require.NoError(t, err)
	b, err := json.Marshal(good)
	require.NoError(t, err)
	require.NotContains(t, string(b), "hf_")
	var raw string
	require.NoError(t, w.gdb.Table("model_credentials").Where("id = ?", good.ID).Pluck("token", &raw).Error)
	require.NotContains(t, raw, "hf_", "it is stored encrypted")

	w.set(func() { w.hold = true })
	_, err = w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, &w.a.ID)
	require.NoError(t, err)
	secrets, err := w.client.CoreV1().Secrets(w.prod.Slug).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, secrets.Items, 1)
	require.Equal(t, "hf_accepted", secrets.Items[0].StringData["token"])
	require.NotContains(t, secrets.Items[0].StringData["spec"], "hf_accepted")

	require.ErrorContains(t, w.svcs.Models.DeleteToken(t.Context(), w.prod.ID, good.ID), "still used by gated")
	require.NoError(t, w.svcs.Models.DeleteToken(t.Context(), w.prod.ID, refused.ID))
	_, err = w.svcs.Models.ReplaceToken(t.Context(), w.prod.ID, good.ID, "nonsense")
	require.Error(t, err)
	_, err = w.svcs.Models.ReplaceToken(t.Context(), w.prod.ID, good.ID, "hf_newer")
	require.NoError(t, err)

	// It is never sent to an address somebody typed.
	_, err = w.svcs.Models.Create(t.Context(), w.prod.ID, service.ModelInput{Name: "mine", Source: db.ModelURL, CredentialID: &good.ID,
		Files: []service.ModelFileInput{{Path: "x", URL: "https://example.com/x"}}})
	require.ErrorContains(t, err, "for Hugging Face only")

	// Another project has no use of it, and sees only the organization's.
	other := w.level(t, "other", nil, 0)
	gated.CredentialID = &good.ID
	_, err = w.svcs.Models.Create(t.Context(), other.ID, gated)
	require.ErrorContains(t, err, "token not found")
	_, err = w.svcs.Models.Lookup(t.Context(), other.ID, "meta/gated", "", &good.ID)
	require.ErrorContains(t, err, "token not found")
	require.ErrorContains(t, w.svcs.Models.DeleteToken(t.Context(), other.ID, good.ID), "token not found")
	_, err = w.svcs.Models.AddToken(t.Context(), other.ID, "shared", "hf_accepted", true)
	require.NoError(t, err)
	for _, p := range []db.Project{w.prod, staging, other} {
		tokens, err := w.svcs.Models.Tokens(t.Context(), p.ID)
		require.NoError(t, err)
		var names []string
		for _, tok := range tokens {
			names = append(names, tok.Name)
		}
		if p.ID == other.ID {
			require.Equal(t, []string{"shared"}, names)
		} else {
			require.Equal(t, []string{"good", "shared"}, names)
		}
	}
}

// A stack's file names the models and the ready check of a service. Applying
// it again asks for nothing, and a new commit or path rolls the service out.
func TestAStackNamesItsModels(t *testing.T) {
	w := newModelWorld(t)
	file := func(revision, mount, more string) string {
		return fmt.Sprintf(`services:
  face:
    image: example/face:1
    x-meshploy:
      ready: {path: /ready, start_secs: 300}
      limit: {at_once: 2, waiting: 8}
      models:
        - name: auraface
          huggingface: fal/AuraFace-v1
          revision: %s
          files: [{path: big.onnx}]
          mount: %s
%s`, revision, mount, more)
	}
	stack, err := w.svcs.Stacks.Create(t.Context(), w.prod.ID, service.CreateStackInput{Name: "faces", Spec: file("main", "/m/a", "")})
	require.NoError(t, err)
	apply := func(spec string) *service.ApplyResult {
		t.Helper()
		require.NoError(t, w.gdb.Model(&db.Stack{}).Where("id = ?", stack.ID).Update("spec", spec).Error)
		res, err := w.svcs.Stacks.Apply(t.Context(), stack.ID, uuid.Nil, nil)
		require.NoError(t, err)
		return res
	}
	face := func() (s db.Service) {
		require.NoError(t, w.gdb.First(&s, "project_id = ? AND name = ?", w.prod.ID, "face").Error)
		return s
	}
	settled := func() {
		t.Helper()
		require.Eventually(t, func() bool {
			var n int64
			w.gdb.Model(&db.Deployment{}).Where("service_id = ? AND status IN ?", face().ID, []db.DeploymentStatus{db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying}).Count(&n)
			return n == 0
		}, 20*time.Second, 50*time.Millisecond)
	}

	res := apply(file("main", "/m/a", ""))
	require.Contains(t, res.Errors[0], "its revision has to be a commit")
	require.Contains(t, res.Errors[0], modelCommit)
	require.Empty(t, res.Deployed, "it is not started without its model")

	res = apply(file(modelCommit, "/m/a", ""))
	require.Empty(t, res.Errors)
	require.Equal(t, []string{"face"}, res.Deployed)
	settled()
	require.Equal(t, "/ready", face().ReadyPath)
	require.Equal(t, []int{2, 8, 30}, []int{face().MaxConcurrent, face().MaxWaiting, face().MaxWaitSecs})
	require.Equal(t, "/m/a", w.workload(t, w.prod, face()).Spec.Template.Spec.Containers[0].VolumeMounts[0].MountPath)

	require.Empty(t, apply(file(modelCommit, "/m/a", "")).Deployed, "nothing changed")
	require.Equal(t, []string{"face"}, apply(file(modelCommit, "/m/b", "")).Deployed)
	settled()
	require.Equal(t, []string{"face"}, apply(file(strings.Repeat("b", 40), "/m/b", "")).Deployed)
	settled()
	require.Equal(t, 2, w.jobs, "one download for each commit")

	// One the file stops naming goes; one added by hand stays.
	mine := auraface()
	mine.Name = "mine"
	own, err := w.svcs.Models.Create(t.Context(), w.prod.ID, mine)
	require.NoError(t, err)
	_, err = w.svcs.Models.Attach(t.Context(), face().ID, own.ID, "/m/mine")
	require.NoError(t, err)
	bare := "services:\n  face:\n    image: example/face:1\n    x-meshploy:\n      models: [{name: mine, mount: /m/other}]\n"
	require.Equal(t, []string{"face"}, apply(bare).Deployed)
	settled()
	attached, err := w.svcs.Models.ForService(t.Context(), face().ID)
	require.NoError(t, err)
	require.Len(t, attached, 1)
	require.Equal(t, "/m/other", attached[0].MountPath)
	require.Equal(t, "/ready", face().ReadyPath, "a file that says nothing of it leaves it")

	require.Contains(t, apply(strings.Replace(bare, "mine, mount", "absent, mount", 1)).Errors[0], "no model of this name")
	taken := strings.Replace(file(strings.Repeat("b", 40), "/m/a", ""), "name: auraface", "name: mine", 1)
	require.Contains(t, apply(taken).Errors[0], "which this stack did not make")
}

func TestFilesThatCanRunCode(t *testing.T) {
	for file, want := range map[string]bool{
		"yolo.pt": true, "a/pytorch_model.bin": true, "pytorch_model-00001-of-00002.bin": true, "X.PKL": true, "training_args.bin": true,
		"model.bin": false, "ggml-base.bin": false, "model.safetensors": false, "q4.gguf": false, "a.onnx": false,
	} {
		require.Equal(t, want, service.RunsCode(file), file)
	}
}

// A copy counts at the size it was made with, however small its model is made
// afterwards.
func TestACopyKeepsTheSizeItWasMadeWith(t *testing.T) {
	w := newModelWorld(t)
	make := func(url string, gb int) service.ModelInput {
		return service.ModelInput{Name: "big", Source: db.ModelURL, StorageGB: gb, Files: []service.ModelFileInput{{Path: "small.json", URL: url}}}
	}
	m, err := w.svcs.Models.Create(t.Context(), w.prod.ID, make("https://example.com/a?sig=secret", 50))
	require.NoError(t, err)
	var stored string
	require.NoError(t, w.gdb.Raw("SELECT url FROM model_files WHERE model_id = ?", m.ID).Scan(&stored).Error)
	require.NotContains(t, stored, "secret", "an address can carry the right to read it")
	_, err = w.svcs.Models.Download(t.Context(), w.prod.ID, m.ID, nil)
	require.NoError(t, err)
	service.ReconcileModelsForTest(w.svcs)
	_, err = w.svcs.Models.Update(t.Context(), w.prod.ID, m.ID, make("https://example.com/b", 1))
	require.NoError(t, err)
	c := w.copies(t)
	require.Len(t, c, 1)
	require.Equal(t, 50, c[0].StorageGB)

	// Nothing starts with it again, so it does not wait out the week.
	require.NoError(t, service.TidyModelsForTest(w.svcs, time.Now().Add(30*time.Minute)))
	require.Len(t, w.copies(t), 1)
	require.NoError(t, service.TidyModelsForTest(w.svcs, time.Now().Add(2*time.Hour)))
	require.Empty(t, w.copies(t))
}
