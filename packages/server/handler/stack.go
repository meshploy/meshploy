package handler

import (
	"context"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

type StackPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	StackID   string `path:"stackId"`
}

type StackProjectPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
}

type ListStacksOutput struct {
	Body []db.Stack
}

type GetStackOutput struct {
	Body *db.Stack
}

type CreateStackBody struct {
	Name string `json:"name"`
	// Spec is optional: a stack from git has none until it syncs, and an empty
	// inline one is filled in the editor. Without omitempty Huma required it,
	// and the console, which sends no spec for a git stack, could not make one.
	Spec      string            `json:"spec,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	// Git source
	GitMode          string  `json:"git_mode,omitempty"` // "" | "file" | "repo"
	GitRepo          string  `json:"git_repo,omitempty"`
	GitBranch        string  `json:"git_branch,omitempty"`
	GitPath          string  `json:"git_path,omitempty"`           // default: docker-compose.yml
	GitIntegrationID *string `json:"git_integration_id,omitempty"` // nil = public
}

type CreateStackInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      CreateStackBody
}

// UpdateStackBody changes only the fields it carries; one left out is kept.
type UpdateStackBody struct {
	Name      string            `json:"name,omitempty"`
	Spec      *string           `json:"spec,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
	// Git source
	GitMode          *string `json:"git_mode,omitempty"`
	GitRepo          *string `json:"git_repo,omitempty"`
	GitBranch        *string `json:"git_branch,omitempty"`
	GitPath          *string `json:"git_path,omitempty"`
	GitIntegrationID *string `json:"git_integration_id,omitempty"` // "" = clear, UUID = set
	// Images the stack's built services keep for rollback
	RollbackEnabled *bool `json:"rollback_enabled,omitempty" doc:"true: each built service keeps its last image_retention images; false: every image"`
	ImageRetention  *int  `json:"image_retention,omitempty" minimum:"1" maximum:"50"`
	// How many services a rollout builds at once
	MaxParallelBuilds *int `json:"max_parallel_builds,omitempty" minimum:"0" maximum:"20" doc:"How many services a rollout builds at once; 0: no cap"`
}

type SyncStackInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	StackID   string `path:"stackId"`
}

type SyncResultOutput struct {
	Body *syncResultBody
}

type syncResultBody struct {
	Stack         *db.Stack `json:"stack"`
	Created       []string  `json:"created"`
	Updated       []string  `json:"updated"`
	Deleted       []string  `json:"deleted"`
	Deployed      []string  `json:"deployed"`
	Queued        []string  `json:"queued"`
	RunID         *string   `json:"run_id,omitempty"`
	Errors        []string  `json:"errors"`
	Warnings      []string  `json:"warnings"`
	SuggestedMode string    `json:"suggested_mode,omitempty"`
	Warning       string    `json:"warning,omitempty"`
}

type UpdateStackInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	StackID   string `path:"stackId"`
	Body      UpdateStackBody
}

type MeshployConfigInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		Spec string `json:"spec" doc:"A compose file"`
	}
}

type MeshployConfigOutput struct {
	Body struct {
		Spec string `json:"spec" doc:"The same file with every x-meshploy setting an apply would default written out"`
	}
}

type ListStackServicesOutput struct {
	Body []db.Service
}

type ApplyStackBody struct {
	EnvOverrides map[string]string `json:"env_overrides,omitempty"`
	// Deploy left out means true: an apply rolls out the services it changed.
	// Sending false reconciles the records and rolls nothing out.
	Deploy *bool `json:"deploy,omitempty" doc:"Roll out the services this apply changes (default true)"`
	// Files are what the compose file names by path - bind-mounted
	// directories, configs - sent by a caller that has them when the server
	// cannot read them: a migration carrying a git stack's files from the old
	// platform's checkout before its repository is reconnected.
	Files map[string]string `json:"files,omitempty" doc:"Files the spec names by path, keyed by that path, for when the server cannot read them"`
}

type ApplyStackInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	StackID   string `path:"stackId"`
	Body      ApplyStackBody
}

type ApplyResultOutput struct {
	Body *applyResultBody
}

type applyResultBody struct {
	Stack    *db.Stack `json:"stack"`
	Created  []string  `json:"created"`
	Updated  []string  `json:"updated"`
	Deleted  []string  `json:"deleted"`
	Deployed []string  `json:"deployed"`
	Queued   []string  `json:"queued" doc:"Services that roll out once what they depend on is up"`
	RunID    *string   `json:"run_id,omitempty" doc:"The record of this apply's rollout, under the stack's runs"`
	Routes   []string  `json:"routes" doc:"Hostnames this apply made or took over for the file's x-meshploy.route declarations"`
	// RoutesDeleted are routes the file no longer declares.
	RoutesDeleted []string `json:"routes_deleted" doc:"Hostnames this apply removed because the file no longer declares them"`
	Errors        []string `json:"errors"`
	Warnings      []string `json:"warnings"`
}

// DestroyStackBody selects how far the destroy goes. Both default to false, so
// a caller that sends an empty body destroys only the services - the choice
// that cannot lose data or take a published hostname out of service.
type DestroyStackBody struct {
	DeleteVolumes bool `json:"delete_volumes" doc:"Also delete the volumes this stack created, and the data in them"`
	DeleteRoutes  bool `json:"delete_routes"  doc:"Also delete the routes this stack created, freeing their hostnames"`
}

type DestroyStackInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	StackID   string `path:"stackId"`
	Body      DestroyStackBody
}

type DestroyResultOutput struct {
	Body *destroyResultBody
}

type destroyResultBody struct {
	Stack     *db.Stack `json:"stack"`
	Destroyed []string  `json:"destroyed"`
	Volumes   []string  `json:"volumes"`
	Routes    []string  `json:"routes"`
	Errors    []string  `json:"errors"`
}

func (h *Handler) registerStackRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-stacks",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks",
		Summary:     "List stacks for a project",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListStacks)

	huma.Register(api, huma.Operation{
		OperationID:   "create-stack",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/stacks",
		Summary:       "Create a new stack",
		Tags:          []string{"Stacks"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 201,
	}, h.CreateStack)

	// What the editor's Add Meshploy config writes: the defaults an apply would
	// use, from the same code, so the two cannot disagree.
	huma.Register(api, huma.Operation{
		OperationID: "add-meshploy-config",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/meshploy-config",
		Summary:     "Write out every x-meshploy setting an apply would default",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.AddMeshployConfig)

	huma.Register(api, huma.Operation{
		OperationID: "get-stack",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}",
		Summary:     "Get a stack",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetStack)

	huma.Register(api, huma.Operation{
		OperationID: "update-stack",
		Method:      "PUT",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}",
		Summary:     "Update a stack's spec and variables",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpdateStack)

	huma.Register(api, huma.Operation{
		OperationID:   "delete-stack",
		Method:        "DELETE",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}",
		Summary:       "Delete a stack",
		Tags:          []string{"Stacks"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 204,
	}, h.DeleteStack)

	huma.Register(api, huma.Operation{
		OperationID: "list-stack-services",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/services",
		Summary:     "List services belonging to a stack",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListStackServices)

	huma.Register(api, huma.Operation{
		OperationID:   "apply-stack",
		MaxBodyBytes:  16 << 20, // the files a caller sends ride along, up to 1 MiB each
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/apply",
		Summary:       "Apply the stack spec — reconcile services",
		Tags:          []string{"Stacks"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 200,
	}, h.ApplyStack)

	// Destroy - the counterpart to apply. Gated on ActionDeploy like apply
	// itself: the pair are the same authority over what this stack is running.
	huma.Register(api, huma.Operation{
		OperationID:   "destroy-stack",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/destroy",
		Summary:       "Destroy the services this stack created, keeping the stack",
		Tags:          []string{"Stacks"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 200,
	}, h.DestroyStack)

	huma.Register(api, huma.Operation{
		OperationID:   "apply-manifest",
		MaxBodyBytes:  8 << 20, // the manifest's files ride along, up to 1 MiB each
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/apply",
		Summary:       "Upsert a stack from an inline compose manifest and reconcile it",
		Tags:          []string{"Stacks"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 200,
	}, h.ApplyManifest)

	huma.Register(api, huma.Operation{
		OperationID:   "sync-stack",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/sync",
		Summary:       "Fetch spec from git source and re-apply",
		Tags:          []string{"Stacks"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 200,
	}, h.SyncStack)

	huma.Register(api, huma.Operation{
		OperationID: "list-stack-runs",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/runs",
		Summary:     "A stack's Syncs and Applies, newest first, with how each rollout went",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListStackRuns)

	huma.Register(api, huma.Operation{
		OperationID: "get-stack-run",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/runs/{runId}",
		Summary:     "One Sync or Apply of a stack, and its rollout service by service",
		Tags:        []string{"Stacks"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetStackRun)
}

func (h *Handler) ListStacks(ctx context.Context, input *StackProjectPathInput) (*ListStacksOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	projectID := r.projectID
	stacks, err := h.svc.Stacks.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if r.limited() {
		mine := stacks[:0]
		for _, s := range stacks {
			if r.inner.Stacks[s.ID] {
				mine = append(mine, s)
			}
		}
		stacks = mine
	}
	return &ListStacksOutput{Body: stacks}, nil
}

func (h *Handler) CreateStack(ctx context.Context, input *CreateStackInput) (*GetStackOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	var gitIntegrationID *uuid.UUID
	if input.Body.GitIntegrationID != nil && *input.Body.GitIntegrationID != "" {
		id, err := parseUUID(*input.Body.GitIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid git_integration_id")
		}
		if err := h.gitIntegrationUsableIn(ctx, input.OrgID, id, input.ProjectID); err != nil {
			return nil, err
		}
		gitIntegrationID = &id
	}
	stack, err := h.svc.Stacks.Create(ctx, projectID, service.CreateStackInput{
		Name:             input.Body.Name,
		Spec:             input.Body.Spec,
		Variables:        input.Body.Variables,
		GitMode:          db.StackGitMode(input.Body.GitMode),
		GitRepo:          input.Body.GitRepo,
		GitBranch:        input.Body.GitBranch,
		GitPath:          input.Body.GitPath,
		GitIntegrationID: gitIntegrationID,
	})
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &GetStackOutput{Body: stack}, nil
}

func (h *Handler) AddMeshployConfig(ctx context.Context, input *MeshployConfigInput) (*MeshployConfigOutput, error) {
	if _, _, _, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionView); err != nil {
		return nil, err
	}
	spec, err := service.FillMeshployDefaults(input.Body.Spec)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	out := &MeshployConfigOutput{}
	out.Body.Spec = spec
	return out, nil
}

func (h *Handler) GetStack(ctx context.Context, input *StackPathInput) (*GetStackOutput, error) {
	_, _, stackID, parentID, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	stack, err := h.svc.Stacks.Get(ctx, stackID, *parentID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetStackOutput{Body: stack}, nil
}

func (h *Handler) UpdateStack(ctx context.Context, input *UpdateStackInput) (*GetStackOutput, error) {
	_, _, stackID, _, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	in := service.UpdateStackInput{
		Name:              input.Body.Name,
		Spec:              input.Body.Spec,
		Variables:         input.Body.Variables,
		GitRepo:           input.Body.GitRepo,
		GitBranch:         input.Body.GitBranch,
		GitPath:           input.Body.GitPath,
		RollbackEnabled:   input.Body.RollbackEnabled,
		ImageRetention:    input.Body.ImageRetention,
		MaxParallelBuilds: input.Body.MaxParallelBuilds,
	}
	if input.Body.GitMode != nil {
		mode := db.StackGitMode(*input.Body.GitMode)
		in.GitMode = &mode
	}
	if input.Body.GitIntegrationID != nil {
		in.UpdateGitIntegration = true
		if *input.Body.GitIntegrationID != "" {
			id, err := parseUUID(*input.Body.GitIntegrationID)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid git_integration_id")
			}
			if err := h.gitIntegrationUsableIn(ctx, input.OrgID, id, input.ProjectID); err != nil {
				return nil, err
			}
			in.GitIntegrationID = &id
		}
	}
	stack, err := h.svc.Stacks.Update(ctx, stackID, in)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &GetStackOutput{Body: stack}, nil
}

func (h *Handler) SyncStack(ctx context.Context, input *SyncStackInput) (*SyncResultOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	projectID, err := parseUUID(input.ProjectID)
	if err != nil {
		return nil, err
	}
	stackID, err := parseUUID(input.StackID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Permissions.CheckAccess(ctx, orgID, userID, stackID, db.ResourceStack, db.ActionDeploy, &projectID); err != nil {
		return nil, huma.Error403Forbidden(err.Error())
	}
	result, err := h.svc.Stacks.Sync(ctx, stackID, userID)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &SyncResultOutput{Body: &syncResultBody{
		Stack:         result.Stack,
		Created:       result.Created,
		Updated:       result.Updated,
		Deleted:       result.Deleted,
		Deployed:      result.Deployed,
		Queued:        result.Queued,
		RunID:         runIDString(result.RunID),
		Errors:        result.Errors,
		Warnings:      result.Warnings,
		SuggestedMode: string(result.SuggestedMode),
		Warning:       result.Warning,
	}}, nil
}

func (h *Handler) DeleteStack(ctx context.Context, input *StackPathInput) (*struct{}, error) {
	_, _, stackID, _, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionDelete, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Stacks.Delete(ctx, stackID); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return nil, nil
}

func (h *Handler) ListStackServices(ctx context.Context, input *StackPathInput) (*ListStackServicesOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	projectID, err := parseUUID(input.ProjectID)
	if err != nil {
		return nil, err
	}
	stackID, err := parseUUID(input.StackID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Permissions.CheckAccess(ctx, orgID, userID, stackID, db.ResourceStack, db.ActionView, &projectID); err != nil {
		return nil, huma.Error403Forbidden(err.Error())
	}
	services, err := h.svc.Stacks.ListServices(ctx, stackID)
	if err != nil {
		return nil, err
	}
	return &ListStackServicesOutput{Body: services}, nil
}

// ApplyManifestInput is the one-shot declarative apply: push an inline compose
// manifest to a project and reconcile it in a single call.
type ApplyManifestInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		Name  string            `json:"name" minLength:"1" maxLength:"100" doc:"Stack name — the manifest is upserted under this name"`
		Spec  string            `json:"spec" minLength:"1" doc:"Docker Compose–style YAML with x-meshploy extensions"`
		Files map[string]string `json:"files,omitempty" doc:"Files the manifest's configs and secrets name by file:, keyed by the path as written"`
		// Variables are write-only: no endpoint returns a stack's variables.
		Variables map[string]string `json:"variables,omitempty" doc:"Values the spec interpolates as ${NAME}; left out, the stack keeps the ones it has"`
		Deploy    *bool             `json:"deploy,omitempty" doc:"Roll out the services this apply changes (default true)"`
	}
}

func (h *Handler) ApplyManifest(ctx context.Context, input *ApplyManifestInput) (*ApplyResultOutput, error) {
	userID, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	result, err := h.svc.Stacks.ApplyManifest(ctx, projectID, service.ManifestInput{
		Name:      input.Body.Name,
		Spec:      input.Body.Spec,
		Files:     input.Body.Files,
		Variables: input.Body.Variables,
	}, userID, service.ApplyOptions{NoDeploy: input.Body.Deploy != nil && !*input.Body.Deploy})
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &ApplyResultOutput{Body: &applyResultBody{
		Stack:         result.Stack,
		Created:       result.Created,
		Updated:       result.Updated,
		Deleted:       result.Deleted,
		Deployed:      result.Deployed,
		Queued:        result.Queued,
		RunID:         runIDString(result.RunID),
		Routes:        result.Routes,
		RoutesDeleted: result.RoutesDeleted,
		Errors:        result.Errors,
		Warnings:      result.Warnings,
	}}, nil
}

func (h *Handler) DestroyStack(ctx context.Context, input *DestroyStackInput) (*DestroyResultOutput, error) {
	_, _, stackID, projectID, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionDeploy, input.ProjectID)
	if err != nil {
		return nil, err
	}
	services, err := h.svc.Stacks.ListServices(ctx, stackID)
	if err != nil {
		return nil, err
	}
	// Its databases go with it, which DeleteWorkload asks to confirm too.
	hasDatabase := slices.ContainsFunc(services, func(s db.Service) bool { return s.Type == db.ServiceTypeDatabase })
	if input.Body.DeleteVolumes || hasDatabase {
		what := "destroyed a stack that holds a database"
		if input.Body.DeleteVolumes {
			what = "destroyed a stack and its volumes"
		}
		if err := h.requireReauthInProduction(ctx, *projectID, what); err != nil {
			return nil, err
		}
	}
	result, err := h.svc.Stacks.Destroy(ctx, stackID, service.DestroyOptions{
		DeleteVolumes: input.Body.DeleteVolumes,
		DeleteRoutes:  input.Body.DeleteRoutes,
	})
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &DestroyResultOutput{Body: &destroyResultBody{
		Stack:     result.Stack,
		Destroyed: result.Destroyed,
		Volumes:   result.Volumes,
		Routes:    result.Routes,
		Errors:    result.Errors,
	}}, nil
}

func (h *Handler) ApplyStack(ctx context.Context, input *ApplyStackInput) (*ApplyResultOutput, error) {
	userID, _, stackID, _, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionDeploy, input.ProjectID)
	if err != nil {
		return nil, err
	}
	result, err := h.svc.Stacks.ApplyWithFiles(ctx, stackID, userID, input.Body.EnvOverrides, input.Body.Files,
		service.ApplyOptions{NoDeploy: input.Body.Deploy != nil && !*input.Body.Deploy})
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &ApplyResultOutput{Body: &applyResultBody{
		Stack:         result.Stack,
		Created:       result.Created,
		Updated:       result.Updated,
		Deleted:       result.Deleted,
		Deployed:      result.Deployed,
		Queued:        result.Queued,
		RunID:         runIDString(result.RunID),
		Routes:        result.Routes,
		RoutesDeleted: result.RoutesDeleted,
		Errors:        result.Errors,
		Warnings:      result.Warnings,
	}}, nil
}

func runIDString(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	v := id.String()
	return &v
}

type StackRunsOutput struct {
	Body []service.StackRunView
}

func (h *Handler) ListStackRuns(ctx context.Context, input *StackPathInput) (*StackRunsOutput, error) {
	_, _, stackID, _, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	runs, err := h.svc.Stacks.ListRuns(ctx, stackID, 50)
	if err != nil {
		return nil, err
	}
	return &StackRunsOutput{Body: runs}, nil
}

type StackRunInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	StackID   string `path:"stackId"`
	RunID     string `path:"runId"`
}

type StackRunOutput struct {
	Body *service.StackRunView
}

func (h *Handler) GetStackRun(ctx context.Context, input *StackRunInput) (*StackRunOutput, error) {
	_, _, stackID, _, err := h.checkAccess(ctx, input.OrgID, input.StackID, db.ResourceStack, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	runID, err := uuid.Parse(input.RunID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid run id")
	}
	run, err := h.svc.Stacks.GetRun(ctx, stackID, runID)
	if err != nil {
		return nil, notFound(err)
	}
	return &StackRunOutput{Body: run}, nil
}
