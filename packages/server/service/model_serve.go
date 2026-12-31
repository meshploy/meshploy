package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
)

// Running a model as an API: an ordinary app of llama.cpp's server with the
// model attached, set up so its owner need know neither. Nothing is special
// about it afterwards; every setting is one of the app's own.

const (
	llamaServerRepo = "ghcr.io/ggml-org/llama.cpp"
	// llamaServerImage is one release for amd64 and arm64, by its digest: it
	// reads files made by strangers, so what runs is what was looked at.
	llamaServerImage = llamaServerRepo + ":server-v1.2.0@sha256:e3f7294ef852457f7eaebcd34bf021e26a5d3433d5f8f01183787debd3e109ca"
	llamaServerPort  = 8080
	// llamaAnswers is how many requests are answered at a time. They share
	// llamaContext, the tokens the server holds in memory.
	llamaAnswers = 2
	llamaContext = 8192
	// llamaCacheMiB is what earlier prompts may hold in memory. The server's
	// own default is more than most of these machines have.
	llamaCacheMiB = 256
	// llamaStartSecs is how long reading the weights from a slow disk may take.
	llamaStartSecs = 900
	// llamaMaxCores is the most processor cores it is given unless its owner
	// says otherwise: past a few, memory is what holds it back.
	llamaMaxCores = 4
)

// ggufPart is one file of a model split into several, of which the server is
// given the first.
var ggufPart = regexp.MustCompile(`-(\d{5})-of-\d{5}\.gguf$`)

// servable is the files of m the server can be started with: GGUF weights,
// without what only goes along with them.
func servable(files []db.ModelFile) []string {
	var out []string
	for _, f := range files {
		name := strings.ToLower(path.Base(f.Path))
		part := ggufPart.FindStringSubmatch(name)
		switch {
		case !strings.HasSuffix(name, ".gguf"), strings.HasPrefix(name, "mmproj"), strings.HasPrefix(name, "mtp-"):
		case part != nil && part[1] != "00001":
		default:
			out = append(out, f.Path)
		}
	}
	slices.Sort(out)
	return out
}

// weightBytes is what file, with the other parts it is split into, adds up to.
func weightBytes(files []db.ModelFile, file string) int64 {
	stem := func(p string) string { return ggufPart.ReplaceAllString(p, "") }
	var n int64
	for _, f := range files {
		if f.Path == file || (stem(f.Path) != f.Path && stem(f.Path) == stem(file)) {
			n += f.SizeBytes
		}
	}
	return n
}

// isLlamaServer reports whether image is a release of llama.cpp's server, which
// is known to run without root and with a read-only disk.
func isLlamaServer(image string) bool {
	return image == llamaServerRepo || strings.HasPrefix(image, llamaServerRepo+":") || strings.HasPrefix(image, llamaServerRepo+"@")
}

// ServeModelInput is which model to run, and under what name.
type ServeModelInput struct {
	ProjectID uuid.UUID
	ModelID   uuid.UUID
	Name      string // the app's; "" for <model>-api
	File      string // which of its GGUF files; "" when there is one
	By        uuid.UUID
}

// ServedModel is the app a model runs as, and how other apps call it.
type ServedModel struct {
	Service    *db.Service
	Deployment *db.Deployment
	Group      *db.VariableGroup
	URL        string
	Model      string // the name to ask it for
}

// servePlan is how a model would be run: the file, and the memory it takes.
type servePlan struct {
	model          *UsableModel
	file           string
	request, limit string
}

func (s *Services) planServe(ctx context.Context, projectID, modelID uuid.UUID, file string) (*servePlan, error) {
	m, err := s.Models.Get(ctx, projectID, modelID)
	if err != nil {
		return nil, err
	}
	files := servable(m.Files)
	switch {
	case len(files) == 0:
		return nil, huma.Error400BadRequest("only a model with a .gguf file can be run as an API: attach this one to an app of your own")
	case file != "" && !slices.Contains(files, file):
		return nil, huma.Error400BadRequest(fmt.Sprintf("%s has no GGUF file %s", m.Name, file))
	case file == "" && len(files) > 1:
		return nil, huma.Error400BadRequest("choose which file to run: " + strings.Join(files, ", "))
	case file == "":
		file = files[0]
	}
	// The weights are read through the page cache, which counts as the app's
	// memory. On top come the context and the server itself.
	weights := weightBytes(m.Files, file)
	if weights == 0 {
		weights = int64(m.StorageGB) << 30 // not known before the first download
	}
	const mib = 1 << 20
	return &servePlan{model: m, file: file, request: fmt.Sprintf("%dMi", weights/mib+1024), limit: fmt.Sprintf("%dMi", weights/mib*5/4+2560)}, nil
}

// ServeCheck is what running a model as an API takes, and what is in the way.
type ServeCheck struct {
	MemoryRequest string
	MemoryLimit   string
	Notes         []MemoryNote
}

// CheckServe says before a model is run whether there is memory for it.
func (s *Services) CheckServe(ctx context.Context, projectID, modelID uuid.UUID, file string) (*ServeCheck, error) {
	p, err := s.planServe(ctx, projectID, modelID, file)
	if err != nil {
		return nil, err
	}
	out := &ServeCheck{MemoryRequest: p.request, MemoryLimit: p.limit, Notes: []MemoryNote{}}
	if s.Models.k8s == nil {
		return out, nil
	}
	app := &db.Service{ProjectID: projectID, Type: db.ServiceTypeApplication, MemoryRequest: p.request, MemoryLimit: p.limit}
	node, err := s.Models.chooseNode(ctx, app, []AttachedModel{{Model: p.model.Model}}, nil)
	if err != nil {
		return nil, badRequest(err)
	}
	notes, err := s.Models.placement.MemoryNotes(ctx, app, node.K8sName)
	if len(notes) > 0 {
		out.Notes = notes
	}
	return out, err
}

func newModelKey() (string, error) {
	secret := make([]byte, 24)
	_, err := rand.Read(secret)
	return "sk-" + hex.EncodeToString(secret), err
}

// ServeModel makes an app that answers requests with a model, as OpenAI's API
// does, and deploys it. It has no address outside the cluster and asks for a
// key, so a route added later opens it to nobody by itself. Its address, key
// and name are kept in a variable group for the apps that call it.
func (s *Services) ServeModel(ctx context.Context, in ServeModelInput) (*ServedModel, error) {
	if !s.Deployments.K8sConfigured() {
		return nil, huma.Error503ServiceUnavailable(ErrK8sNotConfigured.Error())
	}
	plan, err := s.planServe(ctx, in.ProjectID, in.ModelID, in.File)
	if err != nil {
		return nil, err
	}
	m := plan.model
	if in.Name = strings.TrimSpace(in.Name); in.Name == "" {
		in.Name = m.Name + "-api"
	}
	var project db.Project
	if err := s.Models.db.WithContext(ctx).First(&project, "id = ?", in.ProjectID).Error; err != nil {
		return nil, err
	}
	cores, err := s.coresToGive(ctx, project.OrganizationID)
	if err != nil {
		return nil, err
	}
	key, err := newModelKey()
	if err != nil {
		return nil, err
	}
	env := []string{
		modelKeyVar + "=" + key,
		"LLAMA_ARG_MODEL=" + path.Join(DefaultModelPath(m.Name), plan.file),
		"LLAMA_ARG_ALIAS=" + m.Name,
		"LLAMA_ARG_HOST=0.0.0.0",
		fmt.Sprintf("LLAMA_ARG_PORT=%d", llamaServerPort),
		fmt.Sprintf("LLAMA_ARG_CTX_SIZE=%d", llamaContext),
		fmt.Sprintf("LLAMA_ARG_N_PARALLEL=%d", llamaAnswers),
		"LLAMA_ARG_KV_UNIFIED=true",
		fmt.Sprintf("LLAMA_ARG_CACHE_RAM=%d", llamaCacheMiB),
		fmt.Sprintf("LLAMA_ARG_THREADS=%d", cores),
		// Its web page answers without the key, and nobody here uses it.
		"LLAMA_ARG_UI=false",
		"LLAMA_ARG_ENDPOINT_SLOTS=false",
	}
	svc, err := s.Workloads.Create(ctx, in.ProjectID, CreateWorkloadInput{
		Name: in.Name, Image: llamaServerImage, EnvVars: strings.Join(env, "\n"),
		Ports:      []PortInput{{Name: "http", Port: llamaServerPort, IsHTTP: true, IsPrimary: true}},
		CPURequest: "500m", CPULimit: strconv.Itoa(cores),
		MemoryRequest: plan.request, MemoryLimit: plan.limit,
	})
	if err != nil {
		return nil, err
	}
	out, err := s.serveOn(ctx, in, m, svc, &project, key)
	if err != nil {
		// Half of it is of no use to anyone. The group goes with its app.
		_ = s.Workloads.Delete(context.WithoutCancel(ctx), svc.ID)
		return nil, err
	}
	return out, nil
}

// modelURL is where a model's app answers, for the other apps of the cluster.
func modelURL(app, namespace string) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d/v1", app, namespace, llamaServerPort)
}

func (s *Services) serveOn(ctx context.Context, in ServeModelInput, m *UsableModel, svc *db.Service, project *db.Project, key string) (*ServedModel, error) {
	ready, secs := "/health", llamaStartSecs
	atOnce, waiting, wait := llamaAnswers, 10, 120
	svc, err := s.Workloads.Update(ctx, svc.ID, UpdateWorkloadInput{
		ReadyPath: &ready, ReadyStartSecs: &secs,
		MaxConcurrent: &atOnce, MaxWaiting: &waiting, MaxWaitSecs: &wait,
	})
	if err != nil {
		return nil, err
	}
	if err := s.Models.db.WithContext(ctx).Model(svc).Update("restricted", true).Error; err != nil {
		return nil, err
	}
	if _, err := s.Models.Attach(ctx, svc.ID, m.ID, ""); err != nil {
		return nil, err
	}
	api := db.ModelAPI{ServiceID: svc.ID, ModelID: &m.ID}
	if err := s.Models.db.WithContext(ctx).Create(&api).Error; err != nil {
		return nil, err
	}
	out := &ServedModel{Service: svc, Model: m.Name, URL: modelURL(workloadName(ctx, s.Models.db, svc), project.Slug)}
	out.Group, err = s.VariableGroups.Create(ctx, CreateGroupInput{
		ProjectID: in.ProjectID, Name: svc.Name + " access",
		Description: "How your apps call " + m.Name + ". Attach it to an app that does.",
	})
	if err != nil {
		return nil, err
	}
	if err := s.Models.db.WithContext(ctx).Model(&api).Update("group_id", out.Group.ID).Error; err != nil {
		_ = s.VariableGroups.Delete(context.WithoutCancel(ctx), out.Group.ID)
		return nil, err
	}
	for _, item := range []UpsertItemInput{
		{Key: "OPENAI_BASE_URL", Value: out.URL},
		{Key: callerKeyVar, Value: key, IsSecret: true},
		{Key: "OPENAI_MODEL", Value: m.Name},
	} {
		if _, err := s.VariableGroups.UpsertItem(ctx, out.Group.ID, item); err != nil {
			return nil, err
		}
	}
	out.Deployment, err = s.Deployments.Trigger(ctx, TriggerInput{ServiceID: svc.ID, TriggeredBy: in.By})
	return out, err
}

// coresToGive is how many processor cores to let the server use: threads past
// what its machine has only take turns.
func (s *Services) coresToGive(ctx context.Context, orgID uuid.UUID) (int, error) {
	var most float64
	err := s.Models.db.WithContext(ctx).Model(&db.Node{}).
		Where("organization_id = ? AND status = ? AND mesh_role IN ?", orgID, db.NodeOnline, []db.MeshRole{db.MeshRoleWorkload, db.MeshRoleWorkloadBuilder}).
		Select("COALESCE(MAX(cpu_cores), 0)").Scan(&most).Error
	if err != nil {
		return 0, err
	}
	if most == 0 {
		return 2, nil
	}
	return min(max(int(most), 1), llamaMaxCores), nil
}
