package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

type StackService struct {
	db          *gorm.DB
	git         *GitIntegrationService
	workload    *WorkloadService
	volumes     *VolumeService
	routes      *RouteService
	configFiles *ConfigFileService
	// deployment rolls out services this apply just created. Assigned after
	// construction in service.New.
	deployment *DeploymentService
	models     *ModelService
}

// ---------------------------------------------------------------------------
// Input types
// ---------------------------------------------------------------------------

type CreateStackInput struct {
	Name      string
	Spec      string
	Variables map[string]string

	// Git source - set when git_mode != ""
	GitMode          meshdb.StackGitMode
	GitRepo          string
	GitBranch        string
	GitPath          string
	GitIntegrationID *uuid.UUID

	// Template provenance - set when the stack is created from a template.
	TemplateID      string
	TemplateVersion string
}

// UpdateStackInput changes only what it sets: a nil field, an empty name and
// nil variables keep what the stack has.
type UpdateStackInput struct {
	Name      string
	Spec      *string
	Variables map[string]string

	// Git source
	GitMode              *meshdb.StackGitMode
	GitRepo              *string
	GitBranch            *string
	GitPath              *string
	UpdateGitIntegration bool // true = apply GitIntegrationID (even if nil, to clear it)
	GitIntegrationID     *uuid.UUID

	// Images the stack's built services keep for rollback. Set at once on
	// every service that does not say otherwise in the file.
	RollbackEnabled *bool
	ImageRetention  *int
	// MaxParallelBuilds caps the builds a rollout runs at once; 0 is none.
	MaxParallelBuilds *int
}

// SyncResult is returned by Sync after fetching and applying the spec from git.
type SyncResult struct {
	*ApplyResult
	SuggestedMode meshdb.StackGitMode // non-empty when current mode seems wrong
	Warning       string              // human-readable explanation for SuggestedMode
}

// ---------------------------------------------------------------------------
// CRUD
// ---------------------------------------------------------------------------

func (s *StackService) List(ctx context.Context, projectID uuid.UUID) ([]meshdb.Stack, error) {
	var stacks []meshdb.Stack
	err := s.db.WithContext(ctx).
		Where("project_id = ?", projectID).
		Order("created_at DESC").
		Find(&stacks).Error
	return stacks, err
}

func (s *StackService) Get(ctx context.Context, stackID, projectID uuid.UUID) (*meshdb.Stack, error) {
	var stack meshdb.Stack
	err := s.db.WithContext(ctx).First(&stack, "id = ? AND project_id = ?", stackID, projectID).Error
	return &stack, err
}

func (s *StackService) getByID(ctx context.Context, stackID uuid.UUID) (*meshdb.Stack, error) {
	var stack meshdb.Stack
	err := s.db.WithContext(ctx).First(&stack, "id = ?", stackID).Error
	return &stack, err
}

func (s *StackService) Create(ctx context.Context, projectID uuid.UUID, in CreateStackInput) (*meshdb.Stack, error) {
	if in.Name == "" {
		return nil, fmt.Errorf("name is required")
	}
	gitPath := in.GitPath
	if gitPath == "" {
		gitPath = "docker-compose.yml"
	}
	gitBranch := in.GitBranch
	if gitBranch == "" {
		gitBranch = "main"
	}
	vars := strMapToJSONObj(in.Variables)
	stack := &meshdb.Stack{
		ProjectID:        projectID,
		Name:             in.Name,
		Spec:             storedSpec(in.Spec, in.GitMode, in.GitRepo),
		Variables:        vars,
		Status:           meshdb.StackIdle,
		GitMode:          in.GitMode,
		GitRepo:          in.GitRepo,
		GitBranch:        gitBranch,
		GitPath:          gitPath,
		GitIntegrationID: in.GitIntegrationID,
		TemplateID:       in.TemplateID,
		TemplateVersion:  in.TemplateVersion,
	}
	err := s.db.WithContext(ctx).Create(stack).Error
	return stack, err
}

func (s *StackService) Update(ctx context.Context, stackID uuid.UUID, in UpdateStackInput) (*meshdb.Stack, error) {
	var stack meshdb.Stack
	if err := s.db.WithContext(ctx).First(&stack, "id = ?", stackID).Error; err != nil {
		return nil, err
	}
	// Callers send only what changes: the variables page sends variables, the
	// sync banner git_mode. Writing the rest as empty would clear the spec and
	// the git source.
	updates := map[string]any{}
	if in.GitMode != nil {
		stack.GitMode = *in.GitMode
		updates["git_mode"] = *in.GitMode
	}
	if in.GitRepo != nil {
		stack.GitRepo = *in.GitRepo
		updates["git_repo"] = *in.GitRepo
	}
	if in.GitBranch != nil {
		updates["git_branch"] = *in.GitBranch
	}
	if in.GitPath != nil {
		updates["git_path"] = *in.GitPath
	}
	if in.Spec != nil {
		updates["spec"] = storedSpec(*in.Spec, stack.GitMode, stack.GitRepo)
	}
	if in.Name != "" {
		updates["name"] = in.Name
	}
	if in.Variables != nil {
		updates["variables"] = strMapToJSONObj(in.Variables)
	}
	if in.UpdateGitIntegration {
		updates["git_integration_id"] = in.GitIntegrationID
	}
	if in.RollbackEnabled != nil {
		updates["rollback_enabled"] = *in.RollbackEnabled
		stack.RollbackEnabled = *in.RollbackEnabled
	}
	if in.ImageRetention != nil {
		if *in.ImageRetention < 1 {
			return nil, fmt.Errorf("a service keeps at least 1 image")
		}
		updates["image_retention"] = *in.ImageRetention
		stack.ImageRetention = *in.ImageRetention
	}
	if in.MaxParallelBuilds != nil {
		if *in.MaxParallelBuilds < 0 {
			return nil, fmt.Errorf("parallel builds is 0 for no cap, or how many at once")
		}
		updates["max_parallel_builds"] = *in.MaxParallelBuilds
		stack.MaxParallelBuilds = *in.MaxParallelBuilds
	}
	if len(updates) > 0 {
		if err := s.db.WithContext(ctx).Model(&stack).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	if in.RollbackEnabled != nil || in.ImageRetention != nil {
		if err := s.keepImagesAsStack(ctx, &stack); err != nil {
			return nil, err
		}
	}
	return s.getByID(ctx, stackID)
}

// keepImagesAsStack gives the stack's built services its rollback setting
// now, rather than at its next apply: each one whose own x-meshploy says
// nothing about rollback.
func (s *StackService) keepImagesAsStack(ctx context.Context, stack *meshdb.Stack) error {
	own := servicesWithOwnRollback(stack.Spec)
	var ids []uuid.UUID
	if err := s.db.WithContext(ctx).Model(&meshdb.Service{}).
		Joins("JOIN build_configs ON build_configs.service_id = services.id").
		Where("services.stack_id = ? AND build_configs.builder <> ?", stack.ID, meshdb.BuilderImage).
		Where("services.name NOT IN ?", append(own, "")).
		Pluck("services.id", &ids).Error; err != nil {
		return err
	}
	enabled, retention := stack.RollbackEnabled, stack.ImageRetention
	for _, id := range ids {
		if _, err := s.workload.UpsertBuildConfig(ctx, id, UpdateBuildConfigInput{
			RollbackEnabled: &enabled, ImageRetention: &retention,
		}); err != nil {
			return err
		}
	}
	return nil
}

// servicesWithOwnRollback names the services of a compose file that set their
// own x-meshploy rollback, which the stack's setting leaves alone.
func servicesWithOwnRollback(spec string) []string {
	var doc map[string]any
	if yaml.Unmarshal([]byte(spec), &doc) != nil {
		return nil
	}
	var names []string
	for name := range childMap(doc, "services") {
		if _, ok := childMap(childMap(childMap(doc, "services"), name), "x-meshploy")["rollback"]; ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// ManifestInput is one inline compose manifest: the spec plus what the server
// cannot read off the caller's machine.
type ManifestInput struct {
	Name string
	Spec string
	// Files carries what the manifest's configs and secrets name by file:,
	// keyed by the path as written.
	Files map[string]string
	// Variables are the ${NAME} values the spec interpolates. Nil keeps what
	// the stack already has, so a re-apply that sends no secret keeps working.
	Variables map[string]string
}

// ApplyManifest is the one-shot declarative entrypoint used by `meshploy apply`,
// the API apply endpoint, and the apply_manifest MCP tool. It upserts a raw
// (inline-spec) stack keyed by (project, name) and reconciles it, so re-applying
// the same manifest converges in place. Errors if a git-backed stack already
// owns the name (those are reconciled via Sync, not an inline push).
func (s *StackService) ApplyManifest(ctx context.Context, projectID uuid.UUID, in ManifestInput, triggerBy uuid.UUID, opts ...ApplyOptions) (*ApplyResult, error) {
	if in.Name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if in.Spec == "" {
		return nil, fmt.Errorf("spec is required")
	}

	var stack meshdb.Stack
	err := s.db.WithContext(ctx).
		Where("project_id = ? AND name = ?", projectID, in.Name).
		First(&stack).Error
	switch {
	case err == nil:
		if stack.GitMode != meshdb.StackGitModeRaw || stack.GitRepo != "" {
			return nil, fmt.Errorf("stack %q is git-backed; reconcile it with sync instead of an inline apply", in.Name)
		}
		if _, e := s.Update(ctx, stack.ID, UpdateStackInput{Name: in.Name, Spec: &in.Spec, Variables: in.Variables}); e != nil {
			return nil, e
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		created, e := s.Create(ctx, projectID, CreateStackInput{
			Name:      in.Name,
			Spec:      in.Spec,
			Variables: in.Variables,
			GitMode:   meshdb.StackGitModeRaw,
		})
		if e != nil {
			return nil, e
		}
		stack = *created
	default:
		return nil, err
	}

	return s.apply(ctx, stack.ID, triggerBy, nil, mapFileSource(in.Files), applyOptions(opts))
}

func (s *StackService) Delete(ctx context.Context, stackID uuid.UUID) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := forgetResourceGrants(ctx, tx, meshdb.ResourceStack, stackID); err != nil {
			return err
		}
		return tx.Delete(&meshdb.Stack{}, "id = ?", stackID).Error
	})
}

// DestroyOptions selects how much of what the stack created is torn down.
//
// Services always go: they are the thing the stack is running, and a destroy
// that left them is not a destroy. Volumes and routes are opt-in because each
// destroys something the services themselves are not - stored data, and a
// hostname other people have been given.
type DestroyOptions struct {
	DeleteVolumes bool
	DeleteRoutes  bool
}

// DestroyResult reports what a destroy removed, per kind, so the UI can state
// what actually happened rather than what was asked for.
type DestroyResult struct {
	Stack     *meshdb.Stack
	Destroyed []string
	Volumes   []string
	Routes    []string
	Errors    []string
}

// Destroy removes what this stack created, leaving the stack and its spec
// behind - the counterpart to Apply, in the sense terraform destroy is the
// counterpart to terraform apply. Applying again recreates from the same spec.
//
// Order is load-bearing. Services go first: a volume cannot be deleted while it
// is still mounted, and deleting the service is what removes the mount. Routes
// go last, so a hostname stops resolving only once there is nothing behind it.
//
// Each service goes through WorkloadService.Delete, so the cluster workload is
// removed before the row and a later service cannot adopt an orphan.
func (s *StackService) Destroy(ctx context.Context, stackID uuid.UUID, opts DestroyOptions) (*DestroyResult, error) {
	var stack meshdb.Stack
	if err := s.db.WithContext(ctx).First(&stack, "id = ?", stackID).Error; err != nil {
		return nil, err
	}

	result := &DestroyResult{
		Stack:     &stack,
		Destroyed: []string{},
		Volumes:   []string{},
		Routes:    []string{},
		Errors:    []string{},
	}

	var services []meshdb.Service
	if err := s.db.WithContext(ctx).Where("stack_id = ?", stackID).Find(&services).Error; err != nil {
		return nil, err
	}
	if s.workload != nil {
		for _, svc := range services {
			if err := s.workload.Delete(ctx, svc.ID); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("service %s: %v", svc.Name, err))
				continue
			}
			result.Destroyed = append(result.Destroyed, svc.Name)
		}
	}

	if opts.DeleteVolumes && s.volumes != nil {
		var volumes []meshdb.Volume
		if err := s.db.WithContext(ctx).Where("stack_id = ?", stackID).Find(&volumes).Error; err == nil {
			for _, v := range volumes {
				if err := s.volumes.Delete(ctx, v.ID); err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("volume %s: %v", v.Name, err))
					continue
				}
				result.Volumes = append(result.Volumes, v.Name)
			}
		}
	}

	if opts.DeleteRoutes && s.routes != nil {
		var routes []meshdb.Route
		if err := s.db.WithContext(ctx).Where("stack_id = ?", stackID).Find(&routes).Error; err == nil {
			for _, r := range routes {
				if err := s.routes.Delete(ctx, r.ID); err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("route %s: %v", r.Hostname, err))
					continue
				}
				result.Routes = append(result.Routes, r.Hostname)
			}
		}
	}

	// A destroyed stack has nothing deployed. Reflect that rather than leaving
	// the status describing the apply that is no longer true.
	status := meshdb.StackDestroyed
	if len(result.Errors) > 0 {
		status = meshdb.StackFailed
	}
	s.db.WithContext(ctx).Model(&stack).Update("status", status)
	stack.Status = status
	return result, nil
}

// Sync fetches the compose spec from the stack's git source, updates Spec,
// detects mode mismatches, then calls Apply.
func (s *StackService) Sync(ctx context.Context, stackID uuid.UUID, triggeredBy uuid.UUID, opts ...ApplyOptions) (*SyncResult, error) {
	var stack meshdb.Stack
	if err := s.db.WithContext(ctx).Preload("GitIntegration").First(&stack, "id = ?", stackID).Error; err != nil {
		return nil, err
	}
	if stack.GitMode == meshdb.StackGitModeRaw || stack.GitRepo == "" {
		return nil, fmt.Errorf("stack has no git source configured")
	}

	spec, sha, err := s.fetchSpec(ctx, &stack)
	if err != nil {
		return nil, fmt.Errorf("fetch spec: %w", err)
	}

	suggestedMode, warning := detectModeMismatch(stack.GitMode, spec)

	if err := s.db.WithContext(ctx).Model(&stack).Updates(map[string]any{
		"spec":               spec,
		"git_last_synced_at": time.Now(),
		"git_last_sync_sha":  sha,
	}).Error; err != nil {
		return nil, err
	}
	stack.Spec = spec

	files, cleanup := s.gitFileSource(ctx, &stack)
	defer cleanup()
	o := applyOptions(opts)
	o.Kind, o.Commit = "sync", sha
	applyResult, err := s.apply(ctx, stackID, triggeredBy, nil, files, o)
	if err != nil {
		return nil, err
	}
	return &SyncResult{
		ApplyResult:   applyResult,
		SuggestedMode: suggestedMode,
		Warning:       warning,
	}, nil
}

// fetchSpec retrieves the compose file content from the stack's git source.
// Returns the spec content and the commit SHA (best-effort; empty string if unavailable).
func (s *StackService) fetchSpec(ctx context.Context, stack *meshdb.Stack) (spec, sha string, err error) {
	// The same resolution a build uses, so an OAuth token is renewed before it
	// expires rather than used stale.
	creds, err := s.git.cloneCredentials(ctx, stack.GitIntegration, stack.GitRepo)
	if err != nil {
		return "", "", err
	}

	switch stack.GitMode {
	case meshdb.StackGitModeFile:
		spec, sha, err = fetchRawFile(ctx, stack.GitRepo, stack.GitBranch, stack.GitPath, creds.Token)
	case meshdb.StackGitModeRepo:
		spec, sha, err = cloneAndReadFile(ctx, creds, stack.GitBranch, stack.GitPath)
	default:
		err = fmt.Errorf("unsupported git mode: %q", stack.GitMode)
	}
	return
}

// fetchRawFile fetches a single file from a git repo via the GitHub/GitLab raw-content API.
func fetchRawFile(ctx context.Context, repoURL, branch, filePath, token string) (content, sha string, err error) {
	rawURL, err := toRawURL(repoURL, branch, filePath)
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("fetch %s: HTTP %d", rawURL, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}
	// SHA not available from raw file fetch; caller accepts empty string.
	return string(body), "", nil
}

// cloneAndReadFile does a shallow clone and reads the target file from the working tree.
func cloneAndReadFile(ctx context.Context, creds gitCredentials, branch, filePath string) (content, sha string, err error) {
	dir, err := cloneRepo(ctx, creds, branch)
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	data, err := readFileFromClone(dir, filePath)
	if err != nil {
		return "", "", fmt.Errorf("read %s from clone: %w", filePath, err)
	}
	sha, _ = headSHA(dir)
	return string(data), sha, nil
}

// detectModeMismatch parses the spec and advises whether the current git mode is appropriate.
func detectModeMismatch(mode meshdb.StackGitMode, spec string) (suggestedMode meshdb.StackGitMode, warning string) {
	hasLocalContext := specHasLocalBuildContext(spec)
	switch {
	case mode == meshdb.StackGitModeFile && hasLocalContext:
		return meshdb.StackGitModeRepo,
			"This compose file uses local build contexts (build.context with relative paths). Switch to 'Whole repo' mode so build jobs can access the source directories."
	case mode == meshdb.StackGitModeRepo && !hasLocalContext:
		return meshdb.StackGitModeFile,
			"This compose file has no local build contexts. 'Compose file only' mode is sufficient and avoids cloning the full repository."
	}
	return "", ""
}

// specHasLocalBuildContext returns true when any service in the spec
// uses a relative build.context path (indicating the full repo is needed).
func specHasLocalBuildContext(spec string) bool {
	project, err := loadCompose(context.Background(), spec, nil)
	if err != nil {
		return false
	}
	for _, svc := range project.Services {
		if svc.Build != nil {
			ctx := svc.Build.Context
			if ctx != "" && !strings.HasPrefix(ctx, "http://") && !strings.HasPrefix(ctx, "https://") {
				return true
			}
		}
	}
	return false
}

func (s *StackService) ListServices(ctx context.Context, stackID uuid.UUID) ([]meshdb.Service, error) {
	var services []meshdb.Service
	err := s.db.WithContext(ctx).
		Where("stack_id = ?", stackID).
		Order("name ASC").
		Find(&services).Error
	return services, err
}

// ---------------------------------------------------------------------------
// x-meshploy extension types (decoded from compose Extensions map)
// ---------------------------------------------------------------------------

type meshployExt struct {
	Type     string            `json:"type"`
	Files    []meshployFile    `json:"files"`
	Models   []meshployModel   `json:"models"`
	Ready    *meshployReady    `json:"ready"`
	Limit    *meshployLimit    `json:"limit"`
	Source   *meshploySource   `json:"source"`
	Build    *meshployBuild    `json:"build"`
	Deploy   *meshployDeploy   `json:"deploy"`
	Rollback *meshployRollback `json:"rollback"`
	Database *meshployDatabase `json:"database"`
	Route    meshployRoutes    `json:"route"`
}

// meshployFile is a file the template projects into the container. Content has
// already been ${VAR}-substituted by the time the spec reaches here, so a
// generated credential reaches the file without being written into the spec.
type meshployFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type meshployDatabase struct {
	Engine     string `json:"engine"`
	Version    string `json:"version"`
	StorageGB  int    `json:"storage_gb"`
	DBName     string `json:"db_name"`
	DBUser     string `json:"db_user"`
	DBPassword string `json:"db_password"`
}

type meshploySource struct {
	Git           string `json:"git"`
	Branch        string `json:"branch"`
	RootDir       string `json:"root_dir"`
	IntegrationID string `json:"integration_id"`
}

type meshployBuild struct {
	Builder              string `json:"builder"`
	DockerfilePath       string `json:"dockerfile_path"`
	BuilderNode          string `json:"builder_node"`
	BuilderCPURequest    string `json:"builder_cpu_request"`
	BuilderMemoryRequest string `json:"builder_memory_request"`
}

type meshployDeploy struct {
	Replicas      int    `json:"replicas"`
	Port          int    `json:"port"`
	Node          string `json:"node"`
	CPURequest    string `json:"cpu_request"`
	CPULimit      string `json:"cpu_limit"`
	MemoryRequest string `json:"memory_request"`
	MemoryLimit   string `json:"memory_limit"`
}

type meshployRollback struct {
	Enabled   bool `json:"enabled"`
	Retention int  `json:"retention"`
}

// ---------------------------------------------------------------------------
// Apply result
// ---------------------------------------------------------------------------

type ApplyResult struct {
	Stack    *meshdb.Stack
	Created  []string
	Updated  []string
	Deleted  []string
	Deployed []string // services this apply rolled out
	// Queued roll out after what they depend on has: a later layer of the
	// compose file's depends_on, started once the one before it is up.
	Queued []string
	// RunID is the record this apply keeps of its rollout.
	RunID *uuid.UUID
	// Routes are the hostnames this apply made or took over for the file's
	// `x-meshploy.route` declarations; RoutesDeleted the ones it removed
	// because the file no longer names them.
	Routes        []string
	RoutesDeleted []string
	Errors        []string
	Warnings      []string // what could not be carried over exactly, such as a UDP port
}

// ---------------------------------------------------------------------------
// Apply - reconcile DB records from compose-go parsed spec
// ---------------------------------------------------------------------------

func (s *StackService) Apply(ctx context.Context, stackID uuid.UUID, triggerBy uuid.UUID, envOverrides map[string]string, opts ...ApplyOptions) (*ApplyResult, error) {
	return s.apply(ctx, stackID, triggerBy, envOverrides, nil, applyOptions(opts))
}

// ApplyWithFiles applies with the files the spec names by path, sent by a
// caller that has them - as a manifest's are. None sent is a plain Apply.
func (s *StackService) ApplyWithFiles(ctx context.Context, stackID uuid.UUID, triggerBy uuid.UUID, envOverrides, files map[string]string, opts ...ApplyOptions) (*ApplyResult, error) {
	return s.apply(ctx, stackID, triggerBy, envOverrides, mapFileSource(files), applyOptions(opts))
}

// apply reconciles a stack's spec. files reads what its configs and secrets
// name by file:; nil when nothing is available to this apply.
func (s *StackService) apply(ctx context.Context, stackID uuid.UUID, triggerBy uuid.UUID, envOverrides map[string]string, files stackFileSource, opts ApplyOptions) (*ApplyResult, error) {
	var stack meshdb.Stack
	if err := s.db.WithContext(ctx).First(&stack, "id = ?", stackID).Error; err != nil {
		return nil, err
	}
	// A pasted stack saved before its defaults were written out on save.
	if spec := storedSpec(stack.Spec, stack.GitMode, stack.GitRepo); spec != stack.Spec {
		if err := s.db.WithContext(ctx).Model(&stack).Update("spec", spec).Error; err != nil {
			return nil, err
		}
		stack.Spec = spec
	}
	if err := s.db.WithContext(ctx).Model(&stack).Updates(map[string]any{"status": meshdb.StackApplying}).Error; err != nil {
		return nil, err
	}

	// Initialise every slice: a nil slice marshals to JSON null, and the UI reads
	// these as arrays (`result.updated.length`). An apply that creates something
	// but updates nothing would otherwise return "updated": null and crash the
	// page that renders the outcome.
	// Services created by this apply are rolled out at the end; ones that already
	// existed keep whatever run state the operator left them in.
	var createdIDs []uuid.UUID
	var changedSvcs []changedService

	result := &ApplyResult{
		Stack:    &stack,
		Created:  []string{},
		Updated:  []string{},
		Deleted:  []string{},
		Deployed: []string{},
		Errors:   []string{},
		Warnings: []string{},

		Routes:        []string{},
		RoutesDeleted: []string{},
	}

	// Build environment map: stored variables + one-shot overrides.
	envMap := jsonObjToStrMap(stack.Variables)
	for k, v := range envOverrides {
		envMap[k] = v
	}

	project, err := loadCompose(ctx, stack.Spec, envMap)
	if err == nil {
		var notes []string
		notes, err = resolveServiceEnv(ctx, project, stack.Spec, envMap, files)
		result.Warnings = append(result.Warnings, notes...)
	}
	if err != nil {
		_ = s.db.WithContext(ctx).Model(&stack).Updates(map[string]any{"status": meshdb.StackFailed}).Error
		return nil, fmt.Errorf("invalid spec: %w", err)
	}

	// Config file contents are read from a SECOND, uninterpolated parse.
	//
	// compose-go expands $NAME in the spec, and a file's body is literal data
	// that happens to be full of dollars: a bcrypt hash is $2a$10$<salt>, and
	// the salt starts with a letter, so it parses as an undefined variable and
	// is replaced with nothing. That silently produced a truncated htpasswd and
	// a registry whose generated password was rejected. nginx's $host, a shell
	// script, a Prometheus rule - all the same.
	//
	// Interpolation stays on everywhere else, because service environment
	// blocks are how stack variables reach a container.
	rawFiles, rawPaths := s.uninterpolatedFiles(ctx, stack.Spec)

	// Resolve top-level named volumes → PVC records.
	volumesByName := s.resolveNamedVolumes(ctx, stack.ProjectID, stack.ID, stack.Name, project.Volumes, result)

	// Current services in this stack.
	var existing []meshdb.Service
	s.db.WithContext(ctx).Preload("Ports").Where("stack_id = ?", stackID).Find(&existing)
	existingByName := make(map[string]meshdb.Service, len(existing))
	for _, svc := range existing {
		existingByName[svc.Name] = svc
	}

	specNames := make(map[string]struct{}, len(project.Services))

	runOnce := runOnceServices(project.Services)

	for _, svcName := range topoSortServices(project.Services) {
		svcDef := project.Services[svcName]
		specNames[svcName] = struct{}{}
		retries, once := runOnce[svcName]

		ext := decodeExt(svcDef.Extensions)
		isDatabase := ext != nil && ext.Type == "database"
		envVarsStr := envFromMapping(svcDef.Environment)
		hcCmd, hcInterval, hcTimeout, hcRetries, hcStartPeriod := healthcheckFromCompose(svcDef.HealthCheck)

		deployPort := 0
		if ext != nil && ext.Deploy != nil {
			deployPort = ext.Deploy.Port
		}
		ports, portsDeclared, portNotes := stackPorts(svcDef, deployPort)
		svcFiles, fileNotes := s.composeFiles(ctx, stack, project, svcDef, envMap, rawPaths, files)
		svcFiles = append(append([]meshployFile{}, rawFiles[svcName]...), svcFiles...)
		for _, note := range slices.Concat(portNotes, droppedByStack(svcDef), fileNotes) {
			result.Warnings = append(result.Warnings, svcName+": "+note)
		}

		replicas := defaultReplicas
		cpuRequest, cpuLimit := stackCPURequest, appk8s.DefaultCPULimit
		memRequest, memLimit := appk8s.DefaultMemoryRequest, appk8s.DefaultMemoryLimit
		declared := composeResources(svcDef)
		var nodeID *uuid.UUID
		if ext != nil && ext.Deploy != nil {
			for _, f := range []struct {
				v   string
				dst *string
			}{{ext.Deploy.CPURequest, &declared.CPURequest}, {ext.Deploy.CPULimit, &declared.CPULimit},
				{ext.Deploy.MemoryRequest, &declared.MemoryRequest}, {ext.Deploy.MemoryLimit, &declared.MemoryLimit}} {
				if f.v != "" {
					*f.dst = f.v
				}
			}
			if ext.Deploy.Replicas > 0 {
				replicas = ext.Deploy.Replicas
			}
			if ext.Deploy.CPURequest != "" {
				cpuRequest = ext.Deploy.CPURequest
			}
			if ext.Deploy.CPULimit != "" {
				cpuLimit = ext.Deploy.CPULimit
			}
			if ext.Deploy.MemoryRequest != "" {
				memRequest = ext.Deploy.MemoryRequest
			}
			if ext.Deploy.MemoryLimit != "" {
				memLimit = ext.Deploy.MemoryLimit
			}
			if ext.Deploy.Node != "" {
				if id, err := uuid.Parse(ext.Deploy.Node); err == nil {
					nodeID = &id
				}
			}
		}

		existingSvc, exists := existingByName[svcName]
		if exists {
			cpuRequest = orKept(declared.CPURequest, existingSvc.CPURequest, cpuRequest)
			cpuLimit = orKept(declared.CPULimit, existingSvc.CPULimit, cpuLimit)
			memRequest = orKept(declared.MemoryRequest, existingSvc.MemoryRequest, memRequest)
			memLimit = orKept(declared.MemoryLimit, existingSvc.MemoryLimit, memLimit)
		} else {
			cpuRequest = orKept(declared.CPURequest, "", cpuRequest)
			cpuLimit = orKept(declared.CPULimit, "", cpuLimit)
			memRequest = orKept(declared.MemoryRequest, "", memRequest)
			memLimit = orKept(declared.MemoryLimit, "", memLimit)
		}
		if !exists {
			var svc *meshdb.Service
			var createErr error

			if isDatabase && ext.Database != nil {
				dbInput := CreateWorkloadInput{
					StackID:                    &stackID,
					Name:                       svcName,
					Type:                       meshdb.ServiceTypeDatabase,
					Replicas:                   replicas,
					Engine:                     meshdb.DatabaseEngine(ext.Database.Engine),
					Version:                    stackDBVersion(meshdb.DatabaseEngine(ext.Database.Engine), ext.Database.Version, svcDef.Image),
					StorageGB:                  ext.Database.StorageGB,
					CPURequest:                 cpuRequest,
					CPULimit:                   cpuLimit,
					MemoryRequest:              memRequest,
					MemoryLimit:                memLimit,
					DBName:                     ext.Database.DBName,
					DBUser:                     ext.Database.DBUser,
					DBPassword:                 ext.Database.DBPassword,
					HealthcheckCmd:             hcCmd,
					HealthcheckIntervalSecs:    hcInterval,
					HealthcheckTimeoutSecs:     hcTimeout,
					HealthcheckRetries:         hcRetries,
					HealthcheckStartPeriodSecs: hcStartPeriod,
				}
				svc, createErr = s.workload.Create(ctx, stack.ProjectID, dbInput)
			} else {
				input := CreateWorkloadInput{
					StackID:                    &stackID,
					Name:                       svcName,
					Type:                       meshdb.ServiceTypeApplication,
					Image:                      svcDef.Image,
					Ports:                      ports,
					Command:                    svcDef.Entrypoint,
					Args:                       svcDef.Command,
					Replicas:                   replicas,
					CPURequest:                 cpuRequest,
					CPULimit:                   cpuLimit,
					MemoryRequest:              memRequest,
					MemoryLimit:                memLimit,
					EnvVars:                    envVarsStr,
					NodeID:                     nodeID,
					HealthcheckCmd:             hcCmd,
					HealthcheckIntervalSecs:    hcInterval,
					HealthcheckTimeoutSecs:     hcTimeout,
					HealthcheckRetries:         hcRetries,
					HealthcheckStartPeriodSecs: hcStartPeriod,
				}
				svc, createErr = s.workload.Create(ctx, stack.ProjectID, input)
			}
			if createErr != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s: create failed: %v", svcName, createErr))
				continue
			}

			hasBuildContext := svcDef.Build != nil && svcDef.Build.Context != ""
			if !isDatabase && (ext != nil && (ext.Source != nil || ext.Build != nil) || hasBuildContext) {
				if err := s.applyBuildConfig(ctx, svc.ID, svcDef, ext, &stack); err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("%s: build config failed: %v", svcName, err))
				}
			}

			if aliases := composeAliases(svc, svcDef); len(aliases) > 0 {
				s.db.WithContext(ctx).Model(svc).Update("dns_aliases", aliases)
			}
			if once {
				s.db.WithContext(ctx).Model(svc).Updates(map[string]any{"run_once": true, "run_retries": retries})
			}
			s.attachVolumeMounts(ctx, svc.ID, svcDef.Volumes, volumesByName)
			s.syncConfigFiles(ctx, stack, svc.ID, svcName, svcFiles, result)
			result.Created = append(result.Created, svcName)
			if !isDatabase {
				_, err := s.syncExtras(ctx, stack, svc, ext)
				if err != nil {
					// Not started without what it reads.
					result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", svcName, err))
					continue
				}
			}
			createdIDs = append(createdIDs, svc.ID)
		} else {
			updates := map[string]any{
				"image":                         svcDef.Image,
				"replicas":                      replicas,
				"cpu_request":                   cpuRequest,
				"cpu_limit":                     cpuLimit,
				"memory_request":                memRequest,
				"memory_limit":                  memLimit,
				"env_vars":                      envVarsStr,
				"healthcheck_cmd":               hcCmd,
				"healthcheck_interval_secs":     hcInterval,
				"healthcheck_timeout_secs":      hcTimeout,
				"healthcheck_retries":           hcRetries,
				"healthcheck_start_period_secs": hcStartPeriod,
				"command":                       meshdb.StringArray(append([]string{}, svcDef.Entrypoint...)),
				"args":                          meshdb.StringArray(append([]string{}, svcDef.Command...)),
			}
			// Claim a service this stack owns but is not linked to. A database
			// created before the link was carried through, or any service whose
			// link was lost, would otherwise stay orphaned forever: it would not
			// appear in the stack, and destroy would not find it to remove.
			// Re-applying is then enough to repair it, with no migration needed.
			if existingSvc.StackID == nil {
				updates["stack_id"] = stackID
			}
			// What the spec now asks for, against what the service already
			// has. An apply that changes nothing must roll nothing out.
			want := serviceSpec{
				Image:         svcDef.Image,
				EnvVars:       envVarsStr,
				Replicas:      replicas,
				CPURequest:    cpuRequest,
				CPULimit:      cpuLimit,
				MemoryRequest: memRequest,
				MemoryLimit:   memLimit,
				Healthcheck:   hcCmd,
				HCInterval:    hcInterval,
				HCTimeout:     hcTimeout,
				HCRetries:     hcRetries,
				HCStartPeriod: hcStartPeriod,
				Command:       joinArgs(svcDef.Entrypoint),
				Args:          joinArgs(svcDef.Command),
			}
			// Against what the cluster was last given, not against the record:
			// a rollout skipped because a deploy was in flight leaves the record
			// correct and the cluster old, and comparing records then finds
			// nothing to do, forever. An empty fingerprint is unknown, which
			// counts as behind.
			wantPorts := portPrintsFromInputs(ports)
			if isDatabase || !portsDeclared {
				wantPorts = portPrintsFromRows(existingSvc.Ports)
			}
			// A service built from source runs the image its build made; the
			// file's image name is only compose's placeholder for it, so
			// comparing the two called it changed on every apply, and every
			// apply rebuilt it. What decides a rebuild is the code instead.
			built := !isDatabase && (ext != nil && (ext.Source != nil || ext.Build != nil) || svcDef.Build != nil && svcDef.Build.Context != "")
			if built {
				want.Image = existingSvc.Image
				delete(updates, "image")
			}
			changed := existingSvc.DeployedSpecHash != fingerprint(want, wantPorts)
			if built && !changed {
				changed = buildBehind(s.stackCommit(ctx, &stack, existingSvc.ID), s.lastBuiltCommit(ctx, existingSvc.ID), opts.Kind == "sync")
			}
			// The names it answers to are applied with its Services, so a change
			// to them is a change to roll out.
			aliases := composeAliases(&existingSvc, svcDef)
			updates["dns_aliases"] = aliases
			updates["run_once"], updates["run_retries"] = once, retries
			if existingSvc.RunOnce != once || existingSvc.RunRetries != retries {
				changed = true
			}
			if !slices.Equal([]string(existingSvc.DNSAliases), []string(aliases)) {
				changed = true
			}

			if err := s.db.WithContext(ctx).Model(&existingSvc).Updates(updates).Error; err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s: update failed: %v", svcName, err))
				continue
			}
			if !isDatabase && portsDeclared {
				portsChanged, perr := s.syncStackPorts(ctx, existingSvc.ID, ports)
				if perr != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("%s: ports: %v", svcName, perr))
				}
				changed = changed || portsChanged
			}
			// The file is what the service is built from, so it re-states the
			// build each apply, as it re-states everything else.
			if !isDatabase && (ext != nil && (ext.Source != nil || ext.Build != nil) || svcDef.Build != nil && svcDef.Build.Context != "") {
				if err := s.applyBuildConfig(ctx, existingSvc.ID, svcDef, ext, &stack); err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("%s: build config failed: %v", svcName, err))
				}
			}
			if s.attachVolumeMounts(ctx, existingSvc.ID, svcDef.Volumes, volumesByName) {
				changed = true
			}
			if s.syncConfigFiles(ctx, stack, existingSvc.ID, svcName, svcFiles, result) {
				changed = true
			}
			result.Updated = append(result.Updated, svcName)
			if !isDatabase {
				differs, err := s.syncExtras(ctx, stack, &existingSvc, ext)
				if err != nil {
					// What runs keeps running until the file is put right.
					result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", svcName, err))
					continue
				}
				changed = changed || differs
			}
			// Never deployed: only created, never started - not stopped.
			never := existingSvc.DeployedAt == nil
			if changed || never {
				changedSvcs = append(changedSvcs, changedService{
					ID: existingSvc.ID, Name: svcName, Type: existingSvc.Type, Status: existingSvc.Status,
					NeverDeployed: never, Unchanged: !changed,
				})
			}
		}
	}

	// Unlink services no longer in spec.
	for name, svc := range existingByName {
		if _, ok := specNames[name]; !ok {
			s.db.WithContext(ctx).Model(&svc).Update("stack_id", nil)
			result.Deleted = append(result.Deleted, name)
		}
	}

	// The file's routes, now that every service it names exists.
	s.reconcileStackRoutes(ctx, &stack, project, result)

	now := time.Now()
	finalStatus := meshdb.StackIdle
	if len(result.Errors) > 0 {
		finalStatus = meshdb.StackFailed
	}
	s.db.WithContext(ctx).Model(&stack).Updates(map[string]any{
		"status":          finalStatus,
		"last_applied_at": now,
	})
	stack.Status = finalStatus
	stack.LastAppliedAt = &now
	result.Stack = &stack

	// Roll out what this apply created or changed. "Apply" means make it so:
	// leaving new services stopped turns a one-click template into a two-click
	// one, and a changed image that never reaches the cluster looks like an
	// apply that did nothing.
	//
	// rolloutPlan decides which changed services go. A stopped one is never
	// among them, since an apply must not resurrect a service the operator
	// deliberately stopped; it is named in the warnings instead.
	//
	// A failed rollout is reported but does not fail the apply: the records are
	// correct, only the rollout did not land, and that is visible on the
	// service's own page.
	//
	// Before anything deploys, so nothing starts without what it reads.
	result.Warnings = append(result.Warnings, s.attachReferencedGroups(ctx, stackID)...)

	// An instance with no cluster skips the rollout outright. There is nothing
	// to deploy to, that is a supported state for local dev, and reporting it
	// once per created service would repeat one instance-level fact N times.
	if opts.NoDeploy {
		// The caller is staging changes, so what would have rolled out is not
		// advice they need.
		return result, nil
	}

	deploy, warnings := rolloutPlan(changedSvcs)
	result.Warnings = append(result.Warnings, warnings...)

	var roll []rollItem
	for i, id := range createdIDs {
		name := ""
		if i < len(result.Created) {
			name = result.Created[i]
		}
		roll = append(roll, rollItem{ID: id, Name: name, Created: true, Commit: s.stackCommit(ctx, &stack, id), Builds: s.buildsFromSource(ctx, id)})
	}
	for _, c := range deploy {
		roll = append(roll, rollItem{ID: c.ID, Name: c.Name, Commit: s.stackCommit(ctx, &stack, c.ID), Builds: s.buildsFromSource(ctx, c.ID)})
	}
	var layers [][]rollItem
	if s.deployment.K8sConfigured() {
		layers = rolloutLayers(roll, serviceLayers(project.Services))
	}
	run := s.startRun(ctx, stackID, triggerBy, opts, layers)
	if run != nil {
		result.RunID = &run.id
	}
	if len(layers) > 0 {
		// The first layer now, so what cannot start at all - a build with
		// nowhere to push - is in the result; the rest after it, in the order
		// compose starts them, followed on the run's record.
		// A cap on parallel builds starts only that many builds now; the
		// rest of the layer is queued behind them.
		now, later := capBuilds(layers[0], stack.MaxParallelBuilds)
		started := s.triggerLayer(ctx, now, triggerBy, result, run)
		for _, it := range later {
			result.Queued = append(result.Queued, it.Name)
		}
		for _, l := range layers[1:] {
			for _, it := range l {
				result.Queued = append(result.Queued, it.Name)
			}
		}
		s.recordResult(ctx, run, result)
		go s.rolloutInOrder(context.WithoutCancel(ctx), stack.Name, run, started, later, layers[1:], triggerBy, dependsOnOf(project.Services), stack.MaxParallelBuilds)
	} else {
		s.recordResult(ctx, run, result)
		s.finishRun(ctx, run)
	}

	return result, nil
}

// ---------------------------------------------------------------------------
// Volume helpers
// ---------------------------------------------------------------------------

func (s *StackService) resolveNamedVolumes(
	ctx context.Context,
	projectID uuid.UUID,
	stackID uuid.UUID,
	stackName string,
	composeVolumes composetypes.Volumes,
	result *ApplyResult,
) map[string]*meshdb.Volume {
	out := make(map[string]*meshdb.Volume, len(composeVolumes))
	if s.volumes == nil {
		return out
	}
	for volName := range composeVolumes {
		storedName := stackName + "-" + volName
		var existing meshdb.Volume
		if err := s.db.WithContext(ctx).
			Where("project_id = ? AND name = ?", projectID, storedName).
			First(&existing).Error; err == nil {
			// Claim a volume this stack already owns by name. Without this an
			// apply only ever links volumes it creates, so a volume from before
			// stack ownership existed - or from any earlier apply - would stay
			// unlinked forever and a destroy would not see it. Re-applying is
			// therefore enough to repair the link.
			if existing.StackID == nil {
				if err := s.db.WithContext(ctx).Model(&existing).Update("stack_id", stackID).Error; err == nil {
					existing.StackID = &stackID
				}
			}
			out[volName] = &existing
			continue
		}
		// Stack-declared volumes are unpinned: the compose spec says nothing about
		// placement, so let the provisioner choose when the first pod mounts them.
		// Nor size: the default, which a project's limit may lower.
		created, err := s.volumes.Create(ctx, projectID, storedName, 0, nil)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("volume %s: %v", volName, err))
			continue
		}
		// Record which stack produced it, so the UI can show the origin. Set
		// after creation rather than widening VolumeService.Create, which is
		// called from several unrelated paths.
		if err := s.db.WithContext(ctx).Model(created).Update("stack_id", stackID).Error; err == nil {
			created.StackID = &stackID
		}
		out[volName] = created
	}
	return out
}

func (s *StackService) attachVolumeMounts(
	ctx context.Context,
	serviceID uuid.UUID,
	mounts []composetypes.ServiceVolumeConfig,
	volumesByName map[string]*meshdb.Volume,
) (attached bool) {
	if s.volumes == nil {
		return false
	}
	for _, m := range mounts {
		if m.Type != "volume" || m.Source == "" {
			continue
		}
		vol, ok := volumesByName[m.Source]
		if !ok {
			continue
		}
		var existing meshdb.VolumeMount
		if s.db.WithContext(ctx).
			Where("volume_id = ? AND service_id = ?", vol.ID, serviceID).
			First(&existing).Error == nil {
			continue // already attached
		}
		if _, err := s.volumes.Attach(ctx, vol.ID, serviceID, m.Target); err == nil {
			attached = true
		}
	}
	return attached
}

// ---------------------------------------------------------------------------
// Build config
// ---------------------------------------------------------------------------

// buildRootDir is a build context as a folder of the stack's repository.
func buildRootDir(context string, stack *meshdb.Stack) string {
	base := ""
	if stack != nil && stack.GitRepo != "" && stack.GitPath != "" {
		base = path.Dir(strings.TrimPrefix(path.Clean("/"+stack.GitPath), "/"))
	}
	dir := strings.TrimPrefix(path.Clean("/"+path.Join(base, context)), "/")
	if dir == "." {
		return ""
	}
	return dir
}

func (s *StackService) applyBuildConfig(ctx context.Context, serviceID uuid.UUID, svcDef composetypes.ServiceConfig, ext *meshployExt, stack *meshdb.Stack) error {
	builder := meshdb.BuilderRailpack
	// Compose builds a build: section from a Dockerfile, always: its own
	// dockerfile:, or Dockerfile in the context. Handing it to Railpack built a
	// monorepo's twelve services as twelve guesses at its root.
	if svcDef.Build != nil && svcDef.Build.Context != "" {
		builder = meshdb.BuilderDockerfile
	}
	if ext != nil && ext.Build != nil && ext.Build.Builder != "" {
		switch ext.Build.Builder {
		case "railpack":
			builder = meshdb.BuilderRailpack
		case "dockerfile":
			builder = meshdb.BuilderDockerfile
		case "image":
			builder = meshdb.BuilderImage
		}
	}
	if svcDef.Image != "" && (ext == nil || ext.Source == nil || ext.Source.Git == "") {
		builder = meshdb.BuilderImage
	}

	input := UpdateBuildConfigInput{Builder: &builder}

	if ext != nil && ext.Source != nil && ext.Source.Git != "" {
		// Service has its own explicit git source via x-meshploy.
		gitRepo := ext.Source.Git
		input.GitRepo = &gitRepo
		if ext.Source.Branch != "" {
			branch := ext.Source.Branch
			input.Branch = &branch
		}
		if ext.Source.IntegrationID != "" {
			if id, err := uuid.Parse(ext.Source.IntegrationID); err == nil {
				// The spec is whatever its author wrote: an integration it
				// names must be one its project may build from, as on the
				// forms, or it would clone with another's credentials.
				var svc meshdb.Service
				if err := s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", serviceID).Error; err != nil {
					return err
				}
				if s.git == nil || s.git.UsableIn(ctx, svc.Project.OrganizationID, id, svc.ProjectID) != nil {
					return fmt.Errorf("x-meshploy source integration %s is not a git connection this project may use", id)
				}
				input.GitIntegrationID = &id
			}
		}
	} else if stack != nil && stack.GitRepo != "" && svcDef.Build != nil {
		// Service has a native build.context - inherit the stack's git source.
		gitRepo := stack.GitRepo
		branch := stack.GitBranch
		input.GitRepo = &gitRepo
		input.Branch = &branch
		if stack.GitIntegrationID != nil {
			input.GitIntegrationID = stack.GitIntegrationID
		}
	}

	// RootDir is the build.context, which compose resolves against the
	// compose file's own folder: deploy/docker-compose.yml with context: ../api
	// builds from api/, not from ../api above the repository.
	if svcDef.Build != nil && svcDef.Build.Context != "" {
		rootDir := buildRootDir(svcDef.Build.Context, stack)
		input.RootDir = &rootDir
	}

	if svcDef.Build != nil && svcDef.Build.Context != "" {
		dockerfile := svcDef.Build.Dockerfile
		if dockerfile == "" {
			dockerfile = "Dockerfile"
		}
		input.DockerfilePath = &dockerfile
		args := map[string]string{}
		for k, v := range svcDef.Build.Args {
			if v != nil {
				args[k] = *v
			}
		}
		input.BuildArgs = &args
	}

	if ext != nil && ext.Build != nil {
		if ext.Build.DockerfilePath != "" {
			input.DockerfilePath = &ext.Build.DockerfilePath
		}
		if ext.Build.BuilderNode != "" {
			input.BuilderNode = &ext.Build.BuilderNode
		}
		if ext.Build.BuilderCPURequest != "" {
			input.BuilderCPURequest = &ext.Build.BuilderCPURequest
		}
		if ext.Build.BuilderMemoryRequest != "" {
			input.BuilderMemoryRequest = &ext.Build.BuilderMemoryRequest
		}
	}
	if ext != nil && ext.Rollback != nil {
		input.RollbackEnabled = &ext.Rollback.Enabled
		if ext.Rollback.Retention > 0 {
			input.ImageRetention = &ext.Rollback.Retention
		}
	} else if builder != meshdb.BuilderImage {
		// Kept as the stack says, unless the service says otherwise.
		enabled, retention := stack.RollbackEnabled, stack.ImageRetention
		input.RollbackEnabled, input.ImageRetention = &enabled, &retention
	}

	_, err := s.workload.UpsertBuildConfig(ctx, serviceID, input)
	return err
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// runOnceServices are the services a compose file expects to finish rather
// than keep running, with how often a failed run is retried: those another
// service waits for with condition service_completed_successfully, a
// migration or a setup step. restart: "no" alone does not say it - it is
// compose's default, and most long-running services leave it so.
func runOnceServices(services composetypes.Services) map[string]int32 {
	out := map[string]int32{}
	for _, svc := range services {
		for dep, d := range svc.DependsOn {
			if d.Condition != composetypes.ServiceConditionCompletedSuccessfully {
				continue
			}
			var retries int32
			if def, ok := services[dep]; ok {
				if n, found := strings.CutPrefix(def.Restart, "on-failure"); found {
					retries = 3
					if v, err := strconv.Atoi(strings.TrimPrefix(n, ":")); err == nil && v >= 0 {
						retries = int32(v)
					}
				}
			}
			out[dep] = retries
		}
	}
	return out
}

// composeAliases are the further names a compose service is reached by: its
// container_name and its network aliases, as DNS labels, less the name it
// already has. Docker answers to all of them; so must the cluster.
func composeAliases(svc *meshdb.Service, def composetypes.ServiceConfig) meshdb.StringArray {
	own := appK8sName(svc)
	candidates := []string{def.ContainerName}
	nets := make([]string, 0, len(def.Networks))
	for n := range def.Networks {
		nets = append(nets, n)
	}
	sort.Strings(nets)
	for _, n := range nets {
		if cfg := def.Networks[n]; cfg != nil {
			candidates = append(candidates, cfg.Aliases...)
		}
	}
	out := meshdb.StringArray{}
	for _, c := range candidates {
		a := slugify(c)
		if a == "" || a == own || len(a) > 63 || a[0] < 'a' || a[0] > 'z' || slices.Contains(out, a) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// topoSortServices returns service names in dependency order (dependencies first).
func topoSortServices(services composetypes.Services) []string {
	inDegree := make(map[string]int, len(services))
	successors := make(map[string][]string, len(services))

	for name := range services {
		if _, ok := inDegree[name]; !ok {
			inDegree[name] = 0
		}
	}
	for name, svc := range services {
		for dep := range svc.DependsOn {
			successors[dep] = append(successors[dep], name)
			inDegree[name]++
		}
	}

	var queue []string
	for name, deg := range inDegree {
		if deg == 0 {
			queue = append(queue, name)
		}
	}
	sort.Strings(queue)

	var result []string
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		result = append(result, node)
		next := successors[node]
		sort.Strings(next)
		for _, dep := range next {
			inDegree[dep]--
			if inDegree[dep] == 0 {
				queue = append(queue, dep)
				sort.Strings(queue)
			}
		}
	}

	// Cycle fallback: append any unvisited nodes.
	visited := make(map[string]struct{}, len(result))
	for _, n := range result {
		visited[n] = struct{}{}
	}
	var remaining []string
	for name := range services {
		if _, ok := visited[name]; !ok {
			remaining = append(remaining, name)
		}
	}
	sort.Strings(remaining)
	return append(result, remaining...)
}

func healthcheckFromCompose(hc *composetypes.HealthCheckConfig) (cmd string, interval, timeout, retries, startPeriod int32) {
	if hc == nil || hc.Disable || len(hc.Test) == 0 {
		return
	}
	var execCmd []string
	switch hc.Test[0] {
	case "CMD":
		execCmd = hc.Test[1:]
	case "CMD-SHELL":
		if len(hc.Test) >= 2 {
			execCmd = []string{"/bin/sh", "-c", strings.Join(hc.Test[1:], " ")}
		}
	default:
		execCmd = hc.Test
	}
	if len(execCmd) > 0 {
		if b, err := json.Marshal(execCmd); err == nil {
			cmd = string(b)
		}
	}
	if hc.Interval != nil {
		interval = int32(time.Duration(*hc.Interval).Seconds())
	}
	if hc.Timeout != nil {
		timeout = int32(time.Duration(*hc.Timeout).Seconds())
	}
	if hc.Retries != nil {
		retries = int32(*hc.Retries)
	}
	if hc.StartPeriod != nil {
		startPeriod = int32(time.Duration(*hc.StartPeriod).Seconds())
	}
	return
}

func envFromMapping(m composetypes.MappingWithEquals) string {
	parts := make([]string, 0, len(m))
	for k, v := range m {
		if v != nil {
			parts = append(parts, k+"="+*v)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

func decodeExt(exts composetypes.Extensions) *meshployExt {
	raw, ok := exts["x-meshploy"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var ext meshployExt
	if err := json.Unmarshal(b, &ext); err != nil {
		return nil
	}
	return &ext
}

// ---------------------------------------------------------------------------
// Git helpers
// ---------------------------------------------------------------------------

// toRawURL converts a repo URL + branch + file path to a raw-content URL
// for GitHub (github.com → raw.githubusercontent.com) and GitLab (raw API).
func toRawURL(repoURL, branch, filePath string) (string, error) {
	filePath = strings.TrimPrefix(filePath, "/")
	switch {
	case strings.Contains(repoURL, "github.com"):
		// https://github.com/owner/repo  →  https://raw.githubusercontent.com/owner/repo/branch/path
		repo := strings.TrimSuffix(strings.TrimPrefix(repoURL, "https://github.com/"), ".git")
		return fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s", repo, branch, filePath), nil
	case strings.Contains(repoURL, "gitlab.com") || strings.Contains(repoURL, "gitlab"):
		// https://gitlab.com/owner/repo  →  https://gitlab.com/owner/repo/-/raw/branch/path
		base := strings.TrimSuffix(repoURL, ".git")
		return fmt.Sprintf("%s/-/raw/%s/%s", base, branch, filePath), nil
	default:
		return "", fmt.Errorf("unsupported git host for file-only fetch: %s", repoURL)
	}
}

// cloneRepo does a shallow clone into a temp directory and returns the path.
// The credentials go to git as a header on this one command (see gitEnv), not
// into the URL, where git would keep them in .git/config and repeat them in
// its error output; the user name is the provider's own.
func cloneRepo(ctx context.Context, creds gitCredentials, branch string) (string, error) {
	dir, err := os.MkdirTemp("", "meshploy-stack-*")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--branch", branch, creds.URL, dir)
	cmd.Env = append(os.Environ(), creds.gitEnv()...)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("git clone: %w — %s", err, strings.TrimSpace(string(out)))
	}
	return dir, nil
}

// readFileFromClone reads a file from a cloned repo directory. The path is the
// stack's own setting, so it goes through os.Root: a path or a symlink leading
// out of the checkout, to the API's own files, is refused rather than read into
// the stack's spec.
func readFileFromClone(dir, filePath string) ([]byte, error) {
	return readRepoFile(dir, filepath.ToSlash(filepath.Clean(filePath)))
}

// headSHA returns the HEAD commit SHA from a cloned repo directory.
func headSHA(dir string) (string, error) {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func strMapToJSONObj(m map[string]string) meshdb.JSONObject {
	obj := make(meshdb.JSONObject, len(m))
	for k, v := range m {
		obj[k] = v
	}
	return obj
}

func jsonObjToStrMap(obj meshdb.JSONObject) map[string]string {
	m := make(map[string]string, len(obj))
	for k, v := range obj {
		if sv, ok := v.(string); ok {
			m[k] = sv
		}
	}
	return m
}

// uninterpolatedFiles parses the spec with interpolation disabled and returns
// each service's declared files, keyed by service name, and the file: of each
// config and secret exactly as written, keyed "configs/<name>" and
// "secrets/<name>", so it is read relative to the compose file.
//
// The parse is deliberately best-effort: the interpolated parse has already
// succeeded by the time this runs, so a failure here means something specific
// to skipping interpolation. Returning no files then leaves existing config
// files untouched, which beats writing corrupted ones.
func (s *StackService) uninterpolatedFiles(ctx context.Context, spec string) (map[string][]meshployFile, map[string]string) {
	out := map[string][]meshployFile{}
	paths := map[string]string{}
	project, err := loadCompose(ctx, spec, nil, func(o *loader.Options) {
		o.SkipInterpolation = true
		o.ResolvePaths = false
	})
	// A bind mount's source as written, before the loader resolves ./x
	// against a working directory that means nothing here. Read from the YAML
	// itself: a file that interpolates its ports - ${DB_PORT:-5433}:5432 -
	// does not load uninterpolated, and every ./x it mounted was then taken
	// for a path on the host and left out.
	for key, src := range rawBindSources(spec) {
		paths[key] = src
	}
	if err != nil {
		return out, paths
	}
	for name, svcDef := range project.Services {
		if ext := decodeExt(svcDef.Extensions); ext != nil && len(ext.Files) > 0 {
			out[name] = ext.Files
		}
	}
	for name, c := range project.Configs {
		if c.File != "" {
			paths["configs/"+name] = c.File
		}
	}
	for name, c := range project.Secrets {
		if c.File != "" {
			paths["secrets/"+name] = c.File
		}
	}
	return out, paths
}

// syncConfigFiles reconciles the files a stack service declares.
//
// Named per stack and service so re-applying updates the same row instead of
// creating a second file at the same path - an apply is a reconcile, not an
// append. Ownership is recorded so the stack page can show them and destroy can
// find them, the same as services, volumes and routes.
func (s *StackService) syncConfigFiles(
	ctx context.Context,
	stack meshdb.Stack,
	serviceID uuid.UUID,
	svcName string,
	files []meshployFile,
	result *ApplyResult,
) (changed bool) {
	if s.configFiles == nil || len(files) == 0 {
		return false
	}
	// Named after the file, or after its whole path when two files share a
	// name: a bind-mounted directory can hold scripts/seed/x.sql beside
	// scripts/x.sql.
	bases := map[string]int{}
	for _, f := range files {
		bases[path.Base(f.Path)]++
	}
	for _, f := range files {
		name := fmt.Sprintf("%s-%s", svcName, path.Base(f.Path))
		if bases[path.Base(f.Path)] > 1 {
			name = fmt.Sprintf("%s-%s", svcName, strings.ReplaceAll(strings.Trim(f.Path, "/"), "/", "-"))
		}

		var existing meshdb.ConfigFile
		err := s.db.WithContext(ctx).
			Where("project_id = ? AND stack_id = ? AND path = ?", stack.ProjectID, stack.ID, f.Path).
			First(&existing).Error

		in := CreateConfigFileInput{Name: name, Path: f.Path, Content: f.Content, StackID: &stack.ID}
		if err == nil {
			if string(existing.Content) != f.Content || existing.Name != name {
				changed = true
			}
			if _, uerr := s.configFiles.Update(ctx, existing.ID, in); uerr != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s: config %s: %v", svcName, f.Path, uerr))
			}
			// An attach that succeeds is a file this service did not have.
			if aerr := s.configFiles.Attach(ctx, existing.ID, serviceID); aerr == nil {
				changed = true
			}
			continue
		}

		created, cerr := s.configFiles.Create(ctx, stack.ProjectID, in)
		if cerr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: config %s: %v", svcName, f.Path, cerr))
			continue
		}
		changed = true
		if aerr := s.configFiles.Attach(ctx, created.ID, serviceID); aerr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: attach config %s: %v", svcName, f.Path, aerr))
		}
	}
	return changed
}
