package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

func (w *modelWorld) gguf(t *testing.T, name string, files map[string]int64) *db.Model {
	in := service.ModelInput{Name: name, Source: db.ModelURL, StorageGB: 3}
	for p := range files {
		in.Files = append(in.Files, service.ModelFileInput{Path: p, URL: "https://example.com/" + p})
	}
	m, err := w.svcs.Models.Create(t.Context(), w.prod.ID, in)
	require.NoError(t, err)
	for p, size := range files {
		w.set(func() { w.says[p] = smallSum })
		require.NoError(t, w.gdb.Model(&db.ModelFile{}).Where("model_id = ? AND path = ?", m.ID, p).Update("size_bytes", size).Error)
	}
	return m
}

func TestAChatModelRunsAsAnAPI(t *testing.T) {
	w := newModelWorld(t)
	require.NoError(t, w.gdb.Model(&db.Node{}).Where("id = ?", w.b.ID).Update("cpu_cores", 3).Error)
	m := w.gguf(t, "qwen", map[string]int64{"q4/chat-00001-of-00002.gguf": 1 << 30, "q4/chat-00002-of-00002.gguf": 1 << 30, "mmproj-chat.gguf": 1 << 30})

	ran, err := w.svcs.ServeModel(t.Context(), service.ServeModelInput{ProjectID: w.prod.ID, ModelID: m.ID, By: uuid.New()})
	require.NoError(t, err)
	require.Equal(t, "qwen-api", ran.Service.Name)
	require.Equal(t, "http://qwen-api."+w.prod.Slug+".svc.cluster.local:8080/v1", ran.URL)
	d := w.ended(t, ran.Deployment.ID)
	require.Equal(t, db.DeploymentSuccess, d.Status, d.Log)

	c := w.workload(t, w.prod, *ran.Service).Spec.Template.Spec.Containers[0]
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	require.Equal(t, "/models/qwen/q4/chat-00001-of-00002.gguf", env["LLAMA_ARG_MODEL"], "the first part, and not what goes along with it")
	require.Equal(t, "3", env["LLAMA_ARG_THREADS"], "no more threads than its machine has cores")
	require.Equal(t, "/models/qwen", c.VolumeMounts[0].MountPath)
	require.Equal(t, "/health", c.ReadinessProbe.HTTPGet.Path)
	require.Equal(t, int64(3<<30), c.Resources.Requests.Memory().Value(), "both parts and room to work")
	require.Equal(t, int64(5<<30), c.Resources.Limits.Memory().Value())
	require.Equal(t, 2, ran.Service.MaxConcurrent)

	// Nothing outside the cluster reaches it, and it asks for its key.
	var ports []db.ServicePort
	require.NoError(t, w.gdb.Where("service_id = ?", ran.Service.ID).Find(&ports).Error)
	require.Len(t, ports, 1)
	require.False(t, ports[0].IsPublic)
	require.Regexp(t, "^sk-[0-9a-f]{48}$", env["LLAMA_API_KEY"])

	// An app that calls it is given how.
	caller := w.app(t, w.prod, "web")
	require.NoError(t, w.svcs.VariableGroups.Attach(t.Context(), caller.ID, ran.Group.ID))
	vars, err := w.svcs.VariableGroups.CollectEnvVars(t.Context(), caller.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"OPENAI_BASE_URL": ran.URL, "OPENAI_API_KEY": env["LLAMA_API_KEY"], "OPENAI_MODEL": "qwen"}, vars)
}

func TestWhatCannotRunAsAnAPI(t *testing.T) {
	w := newModelWorld(t)
	run := func(m *db.Model, name, file string) error {
		_, err := w.svcs.ServeModel(t.Context(), service.ServeModelInput{ProjectID: w.prod.ID, ModelID: m.ID, Name: name, File: file, By: uuid.New()})
		return err
	}
	face := w.gguf(t, "face", map[string]int64{"face.onnx": 5})
	require.ErrorContains(t, run(face, "", ""), "only a model with a .gguf file")

	two := w.gguf(t, "two", map[string]int64{"a.gguf": 0, "b.gguf": 0})
	require.ErrorContains(t, run(two, "", ""), "choose which file to run: a.gguf, b.gguf")
	require.ErrorContains(t, run(two, "", "c.gguf"), "no GGUF file c.gguf")

	// One that may not be deployed leaves nothing behind.
	hold := &heldProjects{held: map[uuid.UUID]bool{w.prod.ID: true}}
	service.RegisterProjectHold(hold)
	require.ErrorIs(t, run(two, "", "a.gguf"), errHeld)
	hold.set(w.prod.ID, false)
	other := w.level(t, "elsewhere", nil, 0)
	_, err := w.svcs.ServeModel(t.Context(), service.ServeModelInput{ProjectID: other.ID, ModelID: two.ID, File: "a.gguf"})
	require.ErrorContains(t, err, "model not found")
	var services, groups int64
	require.NoError(t, w.gdb.Model(&db.Service{}).Count(&services).Error)
	require.NoError(t, w.gdb.Model(&db.VariableGroup{}).Count(&groups).Error)
	require.Zero(t, services+groups)

	require.NoError(t, run(two, "chat", "b.gguf"))
	var svc db.Service
	require.NoError(t, w.gdb.First(&svc, "name = ?", "chat").Error)
	require.Equal(t, "4096Mi", svc.MemoryRequest, "by the space it may take, until its size is known")
}

// runs is a model running as an API, with an app that calls it.
func (w *modelWorld) runs(t *testing.T) (ran *service.ServedModel, web db.Service) {
	m := w.gguf(t, "qwen", map[string]int64{"q4.gguf": 1 << 30})
	ran, err := w.svcs.ServeModel(t.Context(), service.ServeModelInput{ProjectID: w.prod.ID, ModelID: m.ID, By: uuid.New()})
	require.NoError(t, err)
	require.Equal(t, db.DeploymentSuccess, w.ended(t, ran.Deployment.ID).Status)
	web = w.app(t, w.prod, "web")
	require.NoError(t, w.svcs.VariableGroups.Attach(t.Context(), web.ID, ran.Group.ID))
	require.Equal(t, db.DeploymentSuccess, w.ended(t, w.deploy(t, web).ID).Status)
	return ran, web
}

func envOf(t *testing.T, w *modelWorld, s db.Service, key string) string {
	t.Helper()
	for _, e := range w.workload(t, w.prod, s).Spec.Template.Spec.Containers[0].Env {
		if e.Name == key {
			return e.Value
		}
	}
	return ""
}

func TestAModelServerRunsWithoutRights(t *testing.T) {
	w := newModelWorld(t)
	ran, web := w.runs(t)
	c := w.workload(t, w.prod, *ran.Service).Spec.Template.Spec.Containers[0]
	require.Contains(t, c.Image, "@sha256:", "what runs is what was looked at")
	require.NotNil(t, c.SecurityContext)
	require.True(t, *c.SecurityContext.RunAsNonRoot)
	require.True(t, *c.SecurityContext.ReadOnlyRootFilesystem)
	require.False(t, *c.SecurityContext.AllowPrivilegeEscalation)
	require.Equal(t, "false", envOf(t, w, *ran.Service, "LLAMA_ARG_UI"))
	require.Nil(t, w.workload(t, w.prod, web).Spec.Template.Spec.Containers[0].SecurityContext, "an ordinary app is as its image is")

	// Another image, which may need more, is started as any app is.
	require.NoError(t, w.gdb.Model(&db.Service{}).Where("id = ?", ran.Service.ID).Update("image", "ghcr.io/ggml-org/llama.cpp-other:1").Error)
	d := w.deploy(t, *ran.Service)
	require.Equal(t, db.DeploymentSuccess, w.ended(t, d.ID).Status)
	require.Nil(t, w.workload(t, w.prod, *ran.Service).Spec.Template.Spec.Containers[0].SecurityContext)
}

func TestAModelIsAskedSomething(t *testing.T) {
	w := newModelWorld(t)
	ran, web := w.runs(t)
	reply := `{"choices":[{"finish_reason":"length","message":{"content":" Hello. "}}],"usage":{"completion_tokens":3},"timings":{"predicted_per_second":12.5}}`
	service.UseModelAnswersForTest(w.svcs, func(app string, body []byte) (string, error) {
		require.Equal(t, "qwen-api", app)
		require.Contains(t, string(body), `"content":"Say \"hi\""`)
		return reply, nil
	})
	require.NoError(t, w.gdb.Model(&db.Service{}).Where("id = ?", ran.Service.ID).Update("status", db.ServiceRunning).Error)
	a, err := w.svcs.Models.Ask(t.Context(), ran.Service.ID, ` Say "hi" `)
	require.NoError(t, err)
	require.Equal(t, &service.ModelAnswer{Text: "Hello.", Tokens: 3, PerSecond: 12.5, Cut: true}, a)

	reply = `{"error":{"message":"the request exceeds the context"}}`
	_, err = w.svcs.Models.Ask(t.Context(), ran.Service.ID, `Say "hi"`)
	require.ErrorContains(t, err, "the request exceeds the context")
	_, err = w.svcs.Models.Ask(t.Context(), web.ID, "hi")
	require.ErrorContains(t, err, "does not run a model")
	require.NoError(t, w.gdb.Model(&db.Service{}).Where("id = ?", ran.Service.ID).Update("status", db.ServiceStopped).Error)
	_, err = w.svcs.Models.Ask(t.Context(), ran.Service.ID, "hi")
	require.ErrorContains(t, err, "not running yet")
}

func TestAModelsKeyIsChanged(t *testing.T) {
	w := newModelWorld(t)
	ran, web := w.runs(t)
	require.NoError(t, w.gdb.Model(&db.Service{}).Where("id IN ?", []uuid.UUID{ran.Service.ID, web.ID}).Update("status", db.ServiceRunning).Error)
	old := envOf(t, w, *ran.Service, "LLAMA_API_KEY")
	require.Equal(t, old, envOf(t, w, web, "OPENAI_API_KEY"))
	job := db.Job{ProjectID: w.prod.ID, Name: "nightly", Image: "busybox"}
	require.NoError(t, w.gdb.Create(&job).Error)
	require.NoError(t, w.gdb.Create(&db.JobVariableGroup{JobID: job.ID, GroupID: ran.Group.ID}).Error)

	d, callers, err := w.svcs.Models.ChangeKey(t.Context(), ran.Service.ID)
	require.NoError(t, err)
	require.Len(t, callers, 2)
	require.Equal(t, []any{"web", true, "nightly", false}, []any{callers[0].Name, callers[0].Restarted, callers[1].Name, callers[1].Restarted})
	require.Equal(t, db.DeploymentSuccess, w.ended(t, d.ID).Status)
	key := envOf(t, w, *ran.Service, "LLAMA_API_KEY")
	require.Regexp(t, "^sk-[0-9a-f]{48}$", key)
	require.NotEqual(t, old, key)
	require.Equal(t, "false", envOf(t, w, *ran.Service, "LLAMA_ARG_UI"), "the rest stays as it was")

	// The caller is started again once the model answers with the new key, once.
	deployed := func() (n int64) {
		require.NoError(t, w.gdb.Model(&db.Deployment{}).Where("service_id = ?", web.ID).Count(&n).Error)
		return n
	}
	require.EqualValues(t, 1, deployed())
	service.TellCallersForTest(w.svcs)
	require.EqualValues(t, 2, deployed())
	var last db.Deployment
	require.NoError(t, w.gdb.Order("created_at DESC").First(&last, "service_id = ?", web.ID).Error)
	require.Equal(t, db.DeploymentSuccess, w.ended(t, last.ID).Status)
	require.Equal(t, key, envOf(t, w, web, "OPENAI_API_KEY"))
	service.TellCallersForTest(w.svcs)
	require.EqualValues(t, 2, deployed())

	_, _, err = w.svcs.Models.ChangeKey(t.Context(), web.ID)
	require.ErrorContains(t, err, "does not run a model")
}

func TestModelsWaitForAnUpgradeOfK3s(t *testing.T) {
	w := newModelWorld(t)
	ran, web := w.runs(t)
	require.NoError(t, w.gdb.Model(&db.Service{}).Where("id IN ?", []uuid.UUID{ran.Service.ID, web.ID}).Update("status", db.ServiceRunning).Error)
	d, _, err := w.svcs.Models.ChangeKey(t.Context(), ran.Service.ID)
	require.NoError(t, err)
	require.Equal(t, db.DeploymentSuccess, w.ended(t, d.ID).Status)
	require.NoError(t, w.gdb.Model(&db.ModelCopy{}).Where("TRUE").Update("last_used_at", time.Now().Add(-30*24*time.Hour)).Error)
	left := func() (copies, deployed int64) {
		require.NoError(t, w.gdb.Model(&db.ModelCopy{}).Count(&copies).Error)
		require.NoError(t, w.gdb.Model(&db.Deployment{}).Where("service_id = ?", web.ID).Count(&deployed).Error)
		return copies, deployed
	}
	reconcile := func() {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		w.svcs.Models.StartReconciler(ctx)
	}

	service.HoldForTest(w.svcs, runningK3s())
	reconcile()
	copies, deployed := left()
	require.Equal(t, []int64{1, 1}, []int64{copies, deployed}, "nothing changes during an upgrade")

	service.HoldForTest(w.svcs, hostagent.K3sRun{State: "succeeded"})
	reconcile()
	copies, deployed = left()
	require.Equal(t, []int64{0, 2}, []int64{copies, deployed}, "what waited is done after it")
}

func TestAModelsAppTakesItsVariableGroupWithIt(t *testing.T) {
	w := newModelWorld(t)
	ran, _ := w.runs(t)
	who, err := w.svcs.VariableGroups.Dependents(t.Context(), ran.Service.ID)
	require.NoError(t, err)
	require.Len(t, who, 1)
	require.Equal(t, "web", who[0].Name)
	require.NoError(t, w.svcs.Workloads.Delete(t.Context(), ran.Service.ID))
	require.Error(t, w.gdb.First(&db.VariableGroup{}, "id = ?", ran.Group.ID).Error)

	// What someone added to one is theirs.
	var m db.Model
	require.NoError(t, w.gdb.First(&m, "name = ?", ran.Model).Error)
	kept, err := w.svcs.ServeModel(t.Context(), service.ServeModelInput{ProjectID: w.prod.ID, ModelID: m.ID, By: uuid.New()})
	require.NoError(t, err)
	require.Equal(t, db.DeploymentSuccess, w.ended(t, kept.Deployment.ID).Status)
	require.NoError(t, w.gdb.Create(&db.VariableGroupItem{GroupID: kept.Group.ID, Key: "MINE", Value: "1"}).Error)
	require.NoError(t, w.svcs.Workloads.Delete(t.Context(), kept.Service.ID))
	var items []db.VariableGroupItem
	require.NoError(t, w.gdb.Where("group_id = ?", kept.Group.ID).Find(&items).Error)
	require.Len(t, items, 1)
}

func TestWhetherAModelHasTheMemoryIsSaidBeforeItRuns(t *testing.T) {
	w := newModelWorld(t)
	small := w.gguf(t, "small", map[string]int64{"a.gguf": 1 << 30})
	c, err := w.svcs.CheckServe(t.Context(), w.prod.ID, small.ID, "")
	require.NoError(t, err)
	require.Equal(t, "2048Mi", c.MemoryRequest)
	require.Empty(t, c.Notes)
	big := w.gguf(t, "big", map[string]int64{"a.gguf": 60 << 30})
	c, err = w.svcs.CheckServe(t.Context(), w.prod.ID, big.ID, "")
	require.NoError(t, err)
	require.Len(t, c.Notes, 1)
}
