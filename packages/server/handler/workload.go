package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	svc "github.com/meshploy/packages/server/service"
	"gorm.io/gorm"
)

type WorkloadPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
}

type ListWorkloadsInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
}

type ListWorkloadsOutput struct {
	Body []db.Service
}

type GetWorkloadOutput struct {
	Body *db.Service
}

// ServiceView is a service as its page reads it: the service, what the caller
// may do to it, whether they may add a route to it, and its stack's name for
// someone who may not open the stack.
type ServiceView struct {
	*db.Service
	Can       []db.ResourceAction `json:"can"`
	CanRoute  bool                `json:"can_route"`
	StackName string              `json:"stack_name,omitempty"`
}

type GetServiceViewOutput struct {
	Body ServiceView
}

// PortBody is the wire format for a single port in the create-service request.
type PortBody struct {
	Name      string `json:"name" minLength:"1" maxLength:"64"` // e.g. "http", "grpc"
	Port      int    `json:"port"`                              // container port
	IsHTTP    bool   `json:"is_http"`                           // HTTP/1.1 — routable via proxy
	IsPrimary bool   `json:"is_primary"`                        // health check target
	IsPublic  bool   `json:"is_public"`                         // gets a K8s NodePort
}

type CreateWorkloadInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		Name          string     `json:"name" minLength:"1" maxLength:"100"`
		Image         string     `json:"image,omitempty"`
		NodeID        *string    `json:"node_id,omitempty"`  // nil = auto-schedule
		EnvVars       string     `json:"env_vars,omitempty"` // raw .env block, encrypted at rest
		Ports         []PortBody `json:"ports,omitempty"`    // empty = default single HTTP port 3000
		Replicas      int        `json:"replicas,omitempty"` // 0 = use service layer default (1)
		CPURequest    string     `json:"cpu_request,omitempty"`
		CPULimit      string     `json:"cpu_limit,omitempty"`
		MemoryRequest string     `json:"memory_request,omitempty"`
		MemoryLimit   string     `json:"memory_limit,omitempty"`
		// Optional build config - a BuildConfig row is created alongside the
		// Service when git_repo is provided.
		GitIntegrationID *string `json:"git_integration_id,omitempty"`
		GitRepo          string  `json:"git_repo,omitempty"`
		// FromUpload makes the build config with no repository: the source
		// is a folder sent next to .../source.
		FromUpload            bool     `json:"from_upload,omitempty" doc:"Built from a folder uploaded to .../source, not a repository"`
		Branch                string   `json:"branch,omitempty"`
		Builder               string   `json:"builder,omitempty"`
		DockerfilePath        string   `json:"dockerfile_path,omitempty"`
		RootDir               string   `json:"root_dir,omitempty" doc:"The app's folder in the repository, as apps/web. Empty: its root. A folder also becomes the paths a push must touch to deploy"`
		WorkspaceBuild        bool     `json:"workspace_build,omitempty" doc:"Build root_dir's app from the repository's root, for an app using its JavaScript workspace's packages; its build and start commands name the app"`
		BuildEnvVars          string   `json:"build_env_vars,omitempty" doc:"Build-time variables, KEY=VALUE lines"`
		WatchPaths            []string `json:"watch_paths,omitempty" doc:"Deploy on push only when one of these paths changed. Default: root_dir when set, else every push"`
		InstallCommand        string   `json:"install_command,omitempty" doc:"Replaces the builder's install step (Railpack). Empty: Railpack's own"`
		BuildCommand          string   `json:"build_command,omitempty" doc:"Replaces the builder's build step (Railpack). Empty: Railpack's own"`
		StartCommand          string   `json:"start_command,omitempty" doc:"Run through the image's /bin/sh at start. Empty: the image's own"`
		RegistryIntegrationID *string  `json:"registry_integration_id,omitempty"`
		// BuilderNode is the k8s_node_name to pin builds to ("" = auto-schedule).
		BuilderNode          string `json:"builder_node,omitempty"`
		BuilderCPURequest    string `json:"builder_cpu_request,omitempty"`
		BuilderMemoryRequest string `json:"builder_memory_request,omitempty"`
		BuilderCPULimit      string `json:"builder_cpu_limit,omitempty" doc:"Empty: no cap"`
		BuilderMemoryLimit   string `json:"builder_memory_limit,omitempty" doc:"Empty: 4Gi, or the request when larger"`
		// Database-specific fields - only used when type == "database"
		Type       string `json:"type,omitempty"`        // "application" | "database"
		Engine     string `json:"engine,omitempty"`      // "postgres" | "mysql" | "redis" | "mongodb"
		Version    string `json:"version,omitempty"`     // e.g. "16", "8.0", "7"
		StorageGB  int    `json:"storage_gb,omitempty"`  // GiB; 0 = default (10)
		DBName     string `json:"db_name,omitempty"`     // defaults to service name
		DBUser     string `json:"db_user,omitempty"`     // defaults to service name
		DBPassword string `json:"db_password,omitempty"` // auto-generated if empty
		// PullRegistryIntegrationID - credentials for pulling a private runtime image.
		// Set for image-source services; "" = clear (public image), nil = not set.
		PullRegistryIntegrationID *string `json:"pull_registry_integration_id,omitempty"`
	}
}

type CreateWorkloadOutput struct {
	Body *db.Service
}

func (h *Handler) registerWorkloadRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-services",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services",
		Summary:     "List services in a project",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListWorkloads)

	huma.Register(api, huma.Operation{
		OperationID: "create-service",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services",
		Summary:     "Create a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.CreateWorkload)

	huma.Register(api, huma.Operation{
		OperationID: "get-service",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}",
		Summary:     "Get a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetWorkload)

	huma.Register(api, huma.Operation{
		OperationID: "update-service",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}",
		Summary:     "Update a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.PatchWorkload)

	huma.Register(api, huma.Operation{
		OperationID: "delete-service",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}",
		Summary:     "Delete a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DeleteWorkload)

	huma.Register(api, huma.Operation{
		OperationID: "list-service-dependents",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/dependents",
		Summary:     "Services and jobs, at any level, whose variables come from this service today",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListDependents)

	huma.Register(api, huma.Operation{
		OperationID: "get-project-health",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/health",
		Summary:     "Services in a project that are not staying up, and why, and advice from their last builds",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetProjectHealth)

	huma.Register(api, huma.Operation{
		OperationID:   "dismiss-service-hint",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/hints/{kind}/dismiss",
		Summary:       "Set aside one kind of build hint for a service, for everyone",
		Tags:          []string{"Services"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 204,
	}, h.DismissHint)

	huma.Register(api, huma.Operation{
		OperationID: "start-service",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/start",
		Summary:     "Start a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.StartService)

	huma.Register(api, huma.Operation{
		OperationID: "stop-service",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/stop",
		Summary:     "Stop a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.StopService)

	huma.Register(api, huma.Operation{
		OperationID: "get-service-env-vars",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/env-vars",
		Summary:     "Get decrypted env vars for a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetServiceEnvVars)

	huma.Register(api, huma.Operation{
		OperationID: "get-service-build-config",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config",
		Summary:     "Get build config for a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetServiceBuildConfig)

	huma.Register(api, huma.Operation{
		OperationID: "upsert-service-build-config",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config",
		Summary:     "Create or update build config for a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpsertServiceBuildConfig)

	huma.Register(api, huma.Operation{
		OperationID: "get-service-build-env-vars",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config/env-vars",
		Summary:     "Get build-time environment variables for a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetServiceBuildEnvVars)

	huma.Register(api, huma.Operation{
		OperationID: "put-service-build-env-vars",
		Method:      "PUT",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config/env-vars",
		Summary:     "Set build-time environment variables for a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.PutServiceBuildEnvVars)

	huma.Register(api, huma.Operation{
		OperationID:   "regenerate-deploy-token",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config/deploy-token",
		Summary:       "Regenerate the per-service webhook deploy token",
		Tags:          []string{"Services"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusOK,
	}, func(ctx context.Context, in *WorkloadPathInput) (*GetBuildConfigOutput, error) {
		_, _, serviceID, _, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionUpdate, in.ProjectID)
		if err != nil {
			return nil, err
		}
		if _, err := h.svc.Workloads.RegenerateDeployToken(ctx, serviceID); err != nil {
			return nil, huma.Error404NotFound("build config not found")
		}
		bc, err := h.svc.Workloads.GetBuildConfig(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		return &GetBuildConfigOutput{Body: bc}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-database-config",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-config",
		Summary:     "Get database config for a database service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetDatabaseConfig)

	huma.Register(api, huma.Operation{
		OperationID: "update-database-config",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-config",
		Summary:     "Change a database's network access",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpdateDatabaseConfig)

	huma.Register(api, huma.Operation{
		OperationID: "get-database-password-uses",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-password/uses",
		Summary:     "What a new password for the database would reach",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetDatabasePasswordUses)

	huma.Register(api, huma.Operation{
		OperationID: "change-database-password",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-password",
		Summary:     "Change a database's password, and give it to what connects to it",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ChangeDatabasePassword)

	huma.Register(api, huma.Operation{
		OperationID: "reset-database",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/reset",
		Summary:     "Wipe and re-provision a database (destructive)",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ResetDatabase)

	huma.Register(api, huma.Operation{
		OperationID: "db-schema",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/db/schema",
		Summary:     "Introspect database schema",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DBSchema)

	huma.Register(api, huma.Operation{
		OperationID: "db-query",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/db/query",
		Summary:     "Execute a database query",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DBQuery)

	huma.Register(api, huma.Operation{
		OperationID: "list-service-pods",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/pods",
		Summary:     "List running pods for a service",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListServicePods)

	huma.Register(api, huma.Operation{
		OperationID: "get-pod-metrics",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/pods/metrics",
		Summary:     "Live CPU and memory usage per pod (requires metrics-server)",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetPodMetrics)
}

func (h *Handler) ListWorkloads(ctx context.Context, input *ListWorkloadsInput) (*ListWorkloadsOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	projectID := r.projectID
	services, err := h.svc.Workloads.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if r.limited() {
		mine := services[:0]
		for _, s := range services {
			if r.inner.Services[s.ID] {
				mine = append(mine, s)
			}
		}
		services = mine
	}
	return &ListWorkloadsOutput{Body: services}, nil
}

func (h *Handler) CreateWorkload(ctx context.Context, input *CreateWorkloadInput) (*CreateWorkloadOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	var nodeID *uuid.UUID
	if input.Body.NodeID != nil {
		id, err := parseUUID(*input.Body.NodeID)
		if err != nil {
			return nil, err
		}
		nodeID = &id
	}
	var registryID *uuid.UUID
	if input.Body.RegistryIntegrationID != nil {
		id, err := parseUUID(*input.Body.RegistryIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid registry_integration_id")
		}
		registryID = &id
	}
	var gitIntegrationID *uuid.UUID
	if input.Body.GitIntegrationID != nil {
		id, err := parseUUID(*input.Body.GitIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid git_integration_id")
		}
		if err := h.gitIntegrationUsableIn(ctx, input.OrgID, id, input.ProjectID); err != nil {
			return nil, err
		}
		gitIntegrationID = &id
	}
	var pullRegistryID *uuid.UUID
	if input.Body.PullRegistryIntegrationID != nil && *input.Body.PullRegistryIntegrationID != "" {
		id, err := parseUUID(*input.Body.PullRegistryIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid pull_registry_integration_id")
		}
		pullRegistryID = &id
	}
	if _, err := svc.BuildFolder(input.Body.RootDir); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}

	ports := make([]svc.PortInput, len(input.Body.Ports))
	for i, p := range input.Body.Ports {
		ports[i] = svc.PortInput{
			Name:      p.Name,
			Port:      p.Port,
			IsHTTP:    p.IsHTTP,
			IsPrimary: p.IsPrimary,
			IsPublic:  p.IsPublic,
		}
	}

	service, err := h.svc.Workloads.Create(ctx, projectID, svc.CreateWorkloadInput{
		Name:                      input.Body.Name,
		Image:                     input.Body.Image,
		PullRegistryIntegrationID: pullRegistryID,
		NodeID:                    nodeID,
		EnvVars:                   input.Body.EnvVars,
		Ports:                     ports,
		Replicas:                  input.Body.Replicas,
		CPURequest:                input.Body.CPURequest,
		CPULimit:                  input.Body.CPULimit,
		MemoryRequest:             input.Body.MemoryRequest,
		MemoryLimit:               input.Body.MemoryLimit,
		GitIntegrationID:          gitIntegrationID,
		GitRepo:                   input.Body.GitRepo,
		FromUpload:                input.Body.FromUpload && input.Body.GitRepo == "",
		Branch:                    input.Body.Branch,
		Builder:                   db.BuilderType(input.Body.Builder),
		DockerfilePath:            input.Body.DockerfilePath,
		RootDir:                   input.Body.RootDir,
		WorkspaceBuild:            input.Body.WorkspaceBuild,
		BuildEnvVars:              input.Body.BuildEnvVars,
		WatchPaths:                input.Body.WatchPaths,
		InstallCommand:            input.Body.InstallCommand,
		BuildCommand:              input.Body.BuildCommand,
		StartCommand:              input.Body.StartCommand,
		RegistryIntegrationID:     registryID,
		BuilderNode:               input.Body.BuilderNode,
		BuilderCPURequest:         input.Body.BuilderCPURequest,
		BuilderMemoryRequest:      input.Body.BuilderMemoryRequest,
		BuilderCPULimit:           input.Body.BuilderCPULimit,
		BuilderMemoryLimit:        input.Body.BuilderMemoryLimit,
		Type:                      db.ServiceType(input.Body.Type),
		Engine:                    db.DatabaseEngine(input.Body.Engine),
		Version:                   input.Body.Version,
		StorageGB:                 input.Body.StorageGB,
		DBName:                    input.Body.DBName,
		DBUser:                    input.Body.DBUser,
		DBPassword:                input.Body.DBPassword,
	})
	if err != nil {
		if errors.Is(err, svc.ErrInvalidResources) {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, err
	}
	return &CreateWorkloadOutput{Body: service}, nil
}

func (h *Handler) GetWorkload(ctx context.Context, input *WorkloadPathInput) (*GetServiceViewOutput, error) {
	userID, orgID, serviceID, parentID, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	service, err := h.svc.Workloads.Get(ctx, serviceID, *parentID)
	if err != nil {
		return nil, notFound(err)
	}
	// A route is created in the project, so adding one asks what creating
	// anything in it asks.
	return &GetServiceViewOutput{Body: ServiceView{
		Service:   service,
		Can:       h.svc.Permissions.Actions(ctx, orgID, userID, serviceID, db.ResourceService, parentID),
		CanRoute:  h.svc.Permissions.CheckAccess(ctx, orgID, userID, *parentID, db.ResourceProduction, db.ActionCreate, parentID) == nil,
		StackName: h.svc.Workloads.StackName(ctx, service),
	}}, nil
}

func (h *Handler) DeleteWorkload(ctx context.Context, input *WorkloadPathInput) (*struct{}, error) {
	_, _, serviceID, projectID, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionDelete, input.ProjectID)
	if err != nil {
		return nil, err
	}
	// Its data stays in the cluster, but with no service to reach it.
	s, err := h.svc.Workloads.Get(ctx, serviceID, *projectID)
	if err != nil {
		return nil, notFound(err)
	}
	if s.Type == db.ServiceTypeDatabase {
		if err := h.allow(ctx, eraseData, *projectID); err != nil {
			return nil, err
		}
	}
	return nil, h.svc.Workloads.Delete(ctx, serviceID)
}

func (h *Handler) StartService(ctx context.Context, input *WorkloadPathInput) (*GetWorkloadOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionDeploy, input.ProjectID)
	if err != nil {
		return nil, err
	}
	svc, err := h.svc.Workloads.Start(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetWorkloadOutput{Body: svc}, nil
}

func (h *Handler) StopService(ctx context.Context, input *WorkloadPathInput) (*GetWorkloadOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionDeploy, input.ProjectID)
	if err != nil {
		return nil, err
	}
	svc, err := h.svc.Workloads.Stop(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetWorkloadOutput{Body: svc}, nil
}

// ─── PATCH service ────────────────────────────────────────────────────────────

type PatchWorkloadInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		Name  *string `json:"name,omitempty"`
		Image *string `json:"image,omitempty"`
		// node_id: omit = no change, "" = auto-schedule, UUID = pin to node
		NodeID        *string     `json:"node_id,omitempty"`
		Replicas      *int        `json:"replicas,omitempty"`
		CPURequest    *string     `json:"cpu_request,omitempty"`
		CPULimit      *string     `json:"cpu_limit,omitempty"`
		MemoryRequest *string     `json:"memory_request,omitempty"`
		MemoryLimit   *string     `json:"memory_limit,omitempty"`
		EnvVars       *string     `json:"env_vars,omitempty"`
		Ports         *[]PortBody `json:"ports,omitempty"` // nil = no change; replaces all ports when set
		// pull_registry_integration_id: omit = no change, "" = clear (public image), UUID = set
		PullRegistryIntegrationID *string `json:"pull_registry_integration_id,omitempty"`
		StartCommand              *string `json:"start_command,omitempty" doc:"Run through the image's /bin/sh at start. Omit: no change; empty: the image's own"`
		ReadyPath                 *string `json:"ready_path,omitempty" doc:"Path asked over HTTP before the app gets requests, such as /ready. Empty turns the check off"`
		ReadyPort                 *int    `json:"ready_port,omitempty" doc:"Port the check asks; 0: the primary port"`
		ReadyStartSecs            *int    `json:"ready_start_secs,omitempty" doc:"How long the app may take to answer the first time, in seconds; 0: 60"`
		LivePath                  *string `json:"live_path,omitempty" doc:"Path that restarts the app when it stops answering; empty: nothing does"`
		MaxConcurrent             *int    `json:"max_concurrent,omitempty" doc:"Requests the app takes at once through its routes; 0: any number"`
		MaxWaiting                *int    `json:"max_waiting,omitempty" doc:"Further requests that wait for a place; the rest are answered 503"`
		MaxWaitSecs               *int    `json:"max_wait_secs,omitempty" doc:"How long one waits, in seconds, up to 300; 0: 30"`
	}
}

func (h *Handler) PatchWorkload(ctx context.Context, input *PatchWorkloadInput) (*GetWorkloadOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}

	in := svc.UpdateWorkloadInput{
		Name:          input.Body.Name,
		Image:         input.Body.Image,
		Replicas:      input.Body.Replicas,
		CPURequest:    input.Body.CPURequest,
		CPULimit:      input.Body.CPULimit,
		MemoryRequest: input.Body.MemoryRequest,
		MemoryLimit:   input.Body.MemoryLimit,
		EnvVars:       input.Body.EnvVars,
		StartCommand:  input.Body.StartCommand,

		ReadyPath: input.Body.ReadyPath, ReadyPort: input.Body.ReadyPort,
		ReadyStartSecs: input.Body.ReadyStartSecs, LivePath: input.Body.LivePath,
		MaxConcurrent: input.Body.MaxConcurrent, MaxWaiting: input.Body.MaxWaiting, MaxWaitSecs: input.Body.MaxWaitSecs,
	}
	if input.Body.PullRegistryIntegrationID != nil {
		in.UpdatePullRegistry = true
		if *input.Body.PullRegistryIntegrationID != "" {
			id, err := parseUUID(*input.Body.PullRegistryIntegrationID)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid pull_registry_integration_id")
			}
			in.PullRegistryIntegrationID = &id
		}
		// empty string → PullRegistryIntegrationID stays nil → clears to public image
	}
	if input.Body.NodeID != nil {
		in.UpdateNode = true
		if *input.Body.NodeID != "" {
			id, err := parseUUID(*input.Body.NodeID)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid node_id")
			}
			in.NodeID = &id
		}
		// empty string → NodeID stays nil → auto-schedule
	}
	if input.Body.Ports != nil {
		ports := make([]svc.PortInput, len(*input.Body.Ports))
		for i, p := range *input.Body.Ports {
			ports[i] = svc.PortInput{
				Name:      p.Name,
				Port:      p.Port,
				IsHTTP:    p.IsHTTP,
				IsPrimary: p.IsPrimary,
				IsPublic:  p.IsPublic,
			}
		}
		in.Ports = &ports
	}

	service, err := h.svc.Workloads.Update(ctx, serviceID, in)
	if errors.Is(err, svc.ErrBadReadyCheck) || errors.Is(err, svc.ErrBadRequestLimit) {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if err != nil {
		return nil, err
	}
	return &GetWorkloadOutput{Body: service}, nil
}

// ─── Env vars ─────────────────────────────────────────────────────────────────

type GetEnvVarsOutput struct {
	Body struct {
		EnvVars string `json:"env_vars"`
	}
}

func (h *Handler) GetServiceEnvVars(ctx context.Context, input *WorkloadPathInput) (*GetEnvVarsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	envVars, err := h.svc.Workloads.GetEnvVars(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	out := &GetEnvVarsOutput{}
	out.Body.EnvVars = envVars
	return out, nil
}

// ─── Build config ─────────────────────────────────────────────────────────────

type GetBuildConfigOutput struct {
	Body *db.BuildConfig
}

func (h *Handler) GetServiceBuildConfig(ctx context.Context, input *WorkloadPathInput) (*GetBuildConfigOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	bc, err := h.svc.Workloads.GetBuildConfig(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetBuildConfigOutput{Body: bc}, nil
}

type PatchBuildConfigInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		GitIntegrationID      *string   `json:"git_integration_id,omitempty"`
		GitRepo               *string   `json:"git_repo,omitempty"`
		Branch                *string   `json:"branch,omitempty"`
		Builder               *string   `json:"builder,omitempty"`
		DockerfilePath        *string   `json:"dockerfile_path,omitempty"`
		RootDir               *string   `json:"root_dir,omitempty" doc:"The app's folder in the repository, as apps/web. Omit: no change; empty or \".\": its root"`
		WorkspaceBuild        *bool     `json:"workspace_build,omitempty" doc:"Build root_dir's app from the repository's root, for an app using its JavaScript workspace's packages"`
		InstallCommand        *string   `json:"install_command,omitempty" doc:"Railpack only. Omit: no change; empty: the builder's own"`
		BuildCommand          *string   `json:"build_command,omitempty" doc:"Railpack only. Omit: no change; empty: the builder's own"`
		RegistryIntegrationID *string   `json:"registry_integration_id,omitempty"` // "" = clear
		BuilderNode           *string   `json:"builder_node,omitempty"`            // "" = auto-schedule
		BuilderCPURequest     *string   `json:"builder_cpu_request,omitempty"`
		BuilderMemoryRequest  *string   `json:"builder_memory_request,omitempty"`
		BuilderCPULimit       *string   `json:"builder_cpu_limit,omitempty"`    // "" = no cap
		BuilderMemoryLimit    *string   `json:"builder_memory_limit,omitempty"` // "" = 4Gi, or the request when larger
		RollbackEnabled       *bool     `json:"rollback_enabled,omitempty"`
		ImageRetention        *int      `json:"image_retention,omitempty"`
		AutoDeploy            *bool     `json:"auto_deploy,omitempty"`
		WatchPaths            *[]string `json:"watch_paths,omitempty" doc:"Deploy on push only when one of these paths changed. Empty means every push"`
	}
}

type GetBuildEnvVarsOutput struct {
	Body struct {
		BuildEnvVars string `json:"build_env_vars"`
	}
}

func (h *Handler) UpsertServiceBuildConfig(ctx context.Context, input *PatchBuildConfigInput) (*GetBuildConfigOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}

	in := svc.UpdateBuildConfigInput{
		GitRepo:              input.Body.GitRepo,
		Branch:               input.Body.Branch,
		DockerfilePath:       input.Body.DockerfilePath,
		RootDir:              input.Body.RootDir,
		WorkspaceBuild:       input.Body.WorkspaceBuild,
		InstallCommand:       input.Body.InstallCommand,
		BuildCommand:         input.Body.BuildCommand,
		BuilderNode:          input.Body.BuilderNode,
		BuilderCPURequest:    input.Body.BuilderCPURequest,
		BuilderMemoryRequest: input.Body.BuilderMemoryRequest,
		BuilderCPULimit:      input.Body.BuilderCPULimit,
		BuilderMemoryLimit:   input.Body.BuilderMemoryLimit,
		RollbackEnabled:      input.Body.RollbackEnabled,
		ImageRetention:       input.Body.ImageRetention,
		AutoDeploy:           input.Body.AutoDeploy,
		WatchPaths:           input.Body.WatchPaths,
	}
	if input.Body.GitIntegrationID != nil {
		id, err := parseUUID(*input.Body.GitIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid git_integration_id")
		}
		if err := h.gitIntegrationUsableIn(ctx, input.OrgID, id, input.ProjectID); err != nil {
			return nil, err
		}
		in.GitIntegrationID = &id
	}
	if input.Body.Builder != nil {
		bt := db.BuilderType(*input.Body.Builder)
		in.Builder = &bt
	}
	if input.Body.RegistryIntegrationID != nil {
		if *input.Body.RegistryIntegrationID == "" {
			in.ClearRegistry = true
		} else {
			id, err := parseUUID(*input.Body.RegistryIntegrationID)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid registry_integration_id")
			}
			in.RegistryIntegrationID = &id
		}
	}

	if in.RootDir != nil {
		if _, err := svc.BuildFolder(*in.RootDir); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
	}
	bc, err := h.svc.Workloads.UpsertBuildConfig(ctx, serviceID, in)
	if err != nil {
		if errors.Is(err, svc.ErrInvalidResources) {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, err
	}
	return &GetBuildConfigOutput{Body: bc}, nil
}

func (h *Handler) GetServiceBuildEnvVars(ctx context.Context, input *WorkloadPathInput) (*GetBuildEnvVarsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	val, err := h.svc.Workloads.GetBuildEnvVars(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	out := &GetBuildEnvVarsOutput{}
	out.Body.BuildEnvVars = val
	return out, nil
}

type PutBuildEnvVarsInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		BuildEnvVars string `json:"build_env_vars"`
	}
}

func (h *Handler) PutServiceBuildEnvVars(ctx context.Context, input *PutBuildEnvVarsInput) (*GetBuildEnvVarsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	_, err = h.svc.Workloads.UpsertBuildConfig(ctx, serviceID, svc.UpdateBuildConfigInput{
		BuildEnvVars: &input.Body.BuildEnvVars,
	})
	if err != nil {
		return nil, err
	}
	out := &GetBuildEnvVarsOutput{}
	out.Body.BuildEnvVars = input.Body.BuildEnvVars
	return out, nil
}

type GetDatabaseConfigOutput struct {
	Body *db.DatabaseConfig
}

// GetDatabaseConfig gives the password only to whoever may change the
// database, as revealing a secret asks: it is the database superuser's, and
// whoever holds it can do anything to the data.
func (h *Handler) GetDatabaseConfig(ctx context.Context, input *WorkloadPathInput) (*GetDatabaseConfigOutput, error) {
	userID, orgID, serviceID, projectID, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	dc, err := h.svc.Workloads.GetDatabaseConfig(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	if h.svc.Permissions.CheckAccess(ctx, orgID, userID, serviceID, db.ResourceService, db.ActionUpdate, projectID) != nil {
		hidden := *dc
		hidden.DBPassword, hidden.PasswordHidden = "", true
		dc = &hidden
	}
	return &GetDatabaseConfigOutput{Body: dc}, nil
}

// UpdateDatabaseConfigInput changes only the fields it carries; one left out is
// kept.
type UpdateDatabaseConfigInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		MeshExposed *bool `json:"mesh_exposed,omitempty" doc:"Publish the database's port on every node, so it can be reached over the mesh"`
		NodePort    *int  `json:"node_port,omitempty"    doc:"The port to answer on, 30000-32767. 0 asks the cluster to choose one"`
	}
}

func (h *Handler) UpdateDatabaseConfig(ctx context.Context, input *UpdateDatabaseConfigInput) (*GetDatabaseConfigOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	dc, err := h.svc.Workloads.UpdateDatabaseConfig(ctx, serviceID, svc.UpdateDatabaseConfigInput{
		MeshExposed: input.Body.MeshExposed,
		NodePort:    input.Body.NodePort,
	})
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	return &GetDatabaseConfigOutput{Body: dc}, nil
}

// mayEdit asks what a password change writes in the same questions as editing
// each of those by itself does.
func (h *Handler) mayEdit(ctx context.Context, orgID, userID uuid.UUID) svc.MayEdit {
	types := map[string]db.ResourceType{"service": db.ResourceService, "job": db.ResourceJob, "stack": db.ResourceStack}
	return func(kind string, id, projectID uuid.UUID) bool {
		if t, ok := types[kind]; ok {
			return h.svc.Permissions.CheckAccess(ctx, orgID, userID, id, t, db.ActionUpdate, &projectID) == nil
		}
		_, _, _, _, err := h.checkInside(ctx, orgID.String(), projectID.String(), db.ActionUpdate)
		return err == nil
	}
}

type DatabasePasswordUsesOutput struct {
	Body *svc.PasswordUses
}

func (h *Handler) GetDatabasePasswordUses(ctx context.Context, input *WorkloadPathInput) (*DatabasePasswordUsesOutput, error) {
	userID, orgID, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	uses, err := h.svc.Deployments.PasswordUses(ctx, serviceID, h.mayEdit(ctx, orgID, userID))
	if err != nil {
		return nil, passwordError(err)
	}
	return &DatabasePasswordUsesOutput{Body: uses}, nil
}

type ChangeDatabasePasswordInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		Password string `json:"password,omitempty" doc:"The new password: 12 to 128 letters, digits and - _ . ~. Left out, one is generated"`
	}
}

// ChangeDatabasePasswordOutput never carries the password: whoever may see it
// reads it with the database's configuration.
type ChangeDatabasePasswordOutput struct {
	Body *svc.DatabasePasswordChange
}

func (h *Handler) ChangeDatabasePassword(ctx context.Context, input *ChangeDatabasePasswordInput) (*ChangeDatabasePasswordOutput, error) {
	userID, orgID, serviceID, projectID, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := h.allow(ctx, changeDatabasePassword, *projectID); err != nil {
		return nil, err
	}
	change, err := h.svc.Deployments.ChangeDatabasePassword(ctx, serviceID, input.Body.Password, h.mayEdit(ctx, orgID, userID))
	if err != nil {
		return nil, passwordError(err)
	}
	return &ChangeDatabasePasswordOutput{Body: change}, nil
}

func passwordError(err error) error {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return notFound(err)
	case errors.Is(err, svc.ErrDatabaseBusy), errors.Is(err, svc.ErrDatabaseNotRunning):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error422UnprocessableEntity(err.Error())
}

type ResetDatabaseOutput struct {
	Body *db.Deployment
}

func (h *Handler) ResetDatabase(ctx context.Context, input *WorkloadPathInput) (*ResetDatabaseOutput, error) {
	_, _, serviceID, projectID, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionDelete, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := h.allow(ctx, eraseData, *projectID); err != nil {
		return nil, err
	}
	dep, err := h.svc.Deployments.ResetDatabase(ctx, serviceID)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	return &ResetDatabaseOutput{Body: dep}, nil
}

// ─── DB Explorer ──────────────────────────────────────────────────────────────

type DBSchemaOutput struct {
	Body []svc.SchemaTable
}

func (h *Handler) DBSchema(ctx context.Context, input *WorkloadPathInput) (*DBSchemaOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	tables, err := h.svc.DBExplorer.Schema(ctx, serviceID)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	return &DBSchemaOutput{Body: tables}, nil
}

type DBQueryInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		Query    string `json:"query" minLength:"1" maxLength:"10000"`
		ReadOnly bool   `json:"read_only"`
	}
}

type DBQueryOutput struct {
	Body *svc.QueryResult
}

// DBQuery asks for update unless the query is read-only, and always on
// Postgres: its user is a superuser, so even a SELECT can read the server's
// files (pg_read_file), which a read-only transaction does not stop.
func (h *Handler) DBQuery(ctx context.Context, input *DBQueryInput) (*DBQueryOutput, error) {
	action := db.ActionView
	if !input.Body.ReadOnly {
		action = db.ActionUpdate
	}
	userID, orgID, serviceID, projectID, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, action, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if action == db.ActionView {
		dc, err := h.svc.Workloads.GetDatabaseConfig(ctx, serviceID)
		if err != nil {
			return nil, notFound(err)
		}
		if dc.Engine == db.DatabasePostgres &&
			h.svc.Permissions.CheckAccess(ctx, orgID, userID, serviceID, db.ResourceService, db.ActionUpdate, projectID) != nil {
			return nil, huma.Error403Forbidden("Querying a Postgres database needs permission to change it, because its user can read the server's files even with a SELECT")
		}
	} else if err := h.allow(ctx, writeDatabase, *projectID); err != nil {
		return nil, err
	}
	result, err := h.svc.DBExplorer.Query(ctx, serviceID, input.Body.Query, input.Body.ReadOnly)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	return &DBQueryOutput{Body: result}, nil
}

type ListServicePodsOutput struct {
	Body []appk8s.PodInfo
}

func (h *Handler) ListServicePods(ctx context.Context, input *WorkloadPathInput) (*ListServicePodsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if h.svc.K8s == nil {
		return nil, huma.Error503ServiceUnavailable("kubernetes not available")
	}
	namespace, k8sName, err := h.svc.Workloads.GetK8sInfo(ctx, serviceID)
	if err != nil {
		return nil, huma.Error404NotFound("service not found")
	}
	pods, err := appk8s.ListServicePods(ctx, h.svc.K8s, namespace, k8sName)
	if err != nil {
		return nil, huma.Error500InternalServerError("list pods: " + err.Error())
	}
	if pods == nil {
		pods = []appk8s.PodInfo{}
	}
	return &ListServicePodsOutput{Body: pods}, nil
}

type GetPodMetricsOutput struct {
	Body []appk8s.PodMetrics
}

func (h *Handler) GetPodMetrics(ctx context.Context, input *WorkloadPathInput) (*GetPodMetricsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if h.svc.K8s == nil || h.svc.Cluster == nil {
		return nil, huma.Error503ServiceUnavailable("kubernetes not available")
	}
	namespace, k8sName, err := h.svc.Workloads.GetK8sInfo(ctx, serviceID)
	if err != nil {
		return nil, huma.Error404NotFound("service not found")
	}
	labelSelector := "app=" + k8sName + ",managed-by=meshploy"
	metrics, err := appk8s.GetPodMetrics(ctx, h.svc.Cluster.RestConfig(), namespace, labelSelector)
	if err != nil {
		return nil, huma.Error500InternalServerError("metrics: " + err.Error())
	}
	if metrics == nil {
		metrics = []appk8s.PodMetrics{}
	}
	return &GetPodMetricsOutput{Body: metrics}, nil
}

type ListDependentsOutput struct {
	Body []svc.Dependent
}

// ListDependents is what the delete confirmation lists: who loses variables
// when this service goes.
func (h *Handler) ListDependents(ctx context.Context, input *WorkloadPathInput) (*ListDependentsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	deps, err := h.svc.VariableGroups.Dependents(ctx, serviceID)
	if err != nil {
		return nil, notFound(err)
	}
	return &ListDependentsOutput{Body: deps}, nil
}

type GetProjectHealthOutput struct {
	Body struct {
		// Services maps a service id to what is wrong with it; a service that
		// is fine is absent.
		Services map[string]*svc.Trouble `json:"services"`
		// Hints maps a service id to advice from its last build; a service
		// with none is absent.
		Hints map[string][]svc.Hint `json:"hints"`
	}
}

func (h *Handler) GetProjectHealth(ctx context.Context, input *ProjectPathInput) (*GetProjectHealthOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	projectID := r.projectID
	troubles, err := h.svc.Workloads.Troubles(ctx, projectID)
	if err != nil {
		return nil, notFound(err)
	}
	out := &GetProjectHealthOutput{}
	out.Body.Services = map[string]*svc.Trouble{}
	for id, t := range troubles {
		if !r.limited() || r.inner.Services[id] {
			out.Body.Services[id.String()] = t
		}
	}
	hints, err := h.svc.Workloads.Hints(ctx, projectID)
	if err != nil {
		return nil, huma.Error500InternalServerError("read hints", err)
	}
	out.Body.Hints = map[string][]svc.Hint{}
	for id, hs := range hints {
		if !r.limited() || r.inner.Services[id] {
			out.Body.Hints[id.String()] = hs
		}
	}
	return out, nil
}

type DismissHintInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Kind      string `path:"kind" enum:"start_command,memory,port"`
}

// DismissHint sets a hint aside for everyone who can see the service.
func (h *Handler) DismissHint(ctx context.Context, input *DismissHintInput) (*struct{}, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Workloads.DismissHint(ctx, serviceID, input.Kind); err != nil {
		return nil, notFound(err)
	}
	return nil, nil
}
