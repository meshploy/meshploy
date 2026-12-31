package mcpserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsdk "github.com/mark3labs/mcp-go/server"
	"github.com/meshploy/packages/client"
)

// What the API asks a person to confirm, said before the call is made.
const (
	personOnly           = " Refused to an agent and to an app connected through OAuth: a person does it, in the console or the CLI."
	confirms             = " Refused until the person has confirmed it's them (meshploy auth confirm), and always for an agent."
	confirmsInProduction = " In production, refused until the person has confirmed it's them (meshploy auth confirm), and always for an agent."
)

func (s *srv) registerWriteTools(ms *mcpsdk.MCPServer) {
	// ── Projects ──────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_project",
			mcp.WithDescription("Create a new project (K8s namespace)."),
			mcp.WithString("name", mcp.Required(), mcp.Description("Project name")),
			mcp.WithBoolean("sandboxed", mcp.Description("Run the project's apps and jobs on gVisor. Leave out to follow the organization's setting for new projects")),
		),
		s.handleCreateProject,
	)

	ms.AddTool(
		mcp.NewTool("delete_project",
			mcp.WithDescription("DESTRUCTIVE — delete a project and all its resources. Confirm with the user before calling."+confirmsInProduction),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID or slug")),
		),
		s.handleDeleteProject,
	)

	// ── Secrets ───────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("set_secret",
			mcp.WithDescription("Create or update a secret in a project."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Secret name / key")),
			mcp.WithString("value", mcp.Required(), mcp.Description("Secret value")),
		),
		s.handleSetSecret,
	)

	ms.AddTool(
		mcp.NewTool("delete_secret",
			mcp.WithDescription("DESTRUCTIVE — permanently delete a secret. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Secret name / key")),
		),
		s.handleDeleteSecret,
	)

	// ── Services ──────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_service",
			mcp.WithDescription("Create a new service. Use type=database for managed databases (requires engine). Use git_repo+branch+builder for git-based builds."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Service name")),
			mcp.WithString("image", mcp.Description("Container image (for image-based services)")),
			mcp.WithString("type", mcp.Description("Service type: application (default) or database")),
			mcp.WithString("engine", mcp.Description("Database engine: postgres, mysql, redis, mongodb (required when type=database)")),
			mcp.WithString("version", mcp.Description("Database version: the engine image's tag, e.g. 18 (postgres), 9.7 (mysql), 8 (redis, mongodb), 26.8 (clickhouse). Left out, the newest with long support")),
			mcp.WithString("storage_gb", mcp.Description("Database storage in GiB (default: 10)")),
			mcp.WithString("git_repo", mcp.Description("Git repository URL for build-from-source")),
			mcp.WithString("branch", mcp.Description("Git branch (default: main)")),
			mcp.WithString("root_dir", mcp.Description("The app's folder in the repository when it is not at the root, as apps/web: a monorepo's app. Pushes then deploy it only when they touch that folder")),
			mcp.WithBoolean("workspace_build", mcp.Description("With root_dir: build that app from the repository's root, for an app importing its JavaScript workspace's own packages. Give a build_command and start command narrowed to the app, as pnpm --filter web... run build")),
			mcp.WithString("build_command", mcp.Description("Replaces Railpack's build step")),
			mcp.WithString("build_env_vars", mcp.Description("Build-time variables, KEY=VALUE lines")),
			mcp.WithString("builder", mcp.Description("Builder: railpack (default), dockerfile, or image")),
			mcp.WithString("env_vars", mcp.Description("Runtime env vars as KEY=VALUE lines")),
			mcp.WithString("replicas", mcp.Description("Number of replicas (default: 1)")),
			mcp.WithString("cpu_request", mcp.Description("CPU request, e.g. 100m")),
			mcp.WithString("cpu_limit", mcp.Description("CPU limit, e.g. 500m")),
			mcp.WithString("memory_request", mcp.Description("Memory request, e.g. 128Mi")),
			mcp.WithString("memory_limit", mcp.Description("Memory limit, e.g. 512Mi")),
		),
		s.handleCreateService,
	)

	ms.AddTool(
		mcp.NewTool("update_service",
			mcp.WithDescription("Update service settings (image, replicas, resource limits). Use set_env_vars to change env vars."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("name", mcp.Description("New service name")),
			mcp.WithString("image", mcp.Description("New container image")),
			mcp.WithString("replicas", mcp.Description("Number of replicas")),
			mcp.WithString("cpu_request", mcp.Description("CPU request, e.g. 100m")),
			mcp.WithString("cpu_limit", mcp.Description("CPU limit, e.g. 500m")),
			mcp.WithString("memory_request", mcp.Description("Memory request, e.g. 128Mi")),
			mcp.WithString("memory_limit", mcp.Description("Memory limit, e.g. 512Mi")),
			mcp.WithString("ready_path", mcp.Description("Path asked over HTTP before the app gets requests, e.g. /ready. Takes effect at the next deploy. \"none\" turns the check off")),
			mcp.WithNumber("ready_port", mcp.Description("Port the ready check asks (0: the primary port)")),
			mcp.WithNumber("ready_start_secs", mcp.Description("Seconds the app may take to answer the first time (0: 60, at most 3600). Raise it for an app that loads a model")),
			mcp.WithString("live_path", mcp.Description("Path that restarts the app when it stops answering. \"none\" removes it")),
			mcp.WithNumber("max_concurrent", mcp.Description("Requests the app takes at once through its routes, for heavy work such as running a model (0: any number). Applies at once, with no deploy")),
			mcp.WithNumber("max_waiting", mcp.Description("Further requests that wait for a place. The rest get 503 with Retry-After")),
			mcp.WithNumber("max_wait_secs", mcp.Description("How long a request waits, in seconds (0: 30, at most 300)")),
		),
		s.handleUpdateService,
	)

	ms.AddTool(
		mcp.NewTool("set_env_vars",
			mcp.WithDescription("Set runtime env vars for a service. Provide all vars as KEY=VALUE lines — this replaces the existing set."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("env_vars", mcp.Required(), mcp.Description("Env vars as KEY=VALUE lines, e.g. PORT=3000\\nNODE_ENV=production")),
		),
		s.handleSetEnvVars,
	)

	ms.AddTool(
		mcp.NewTool("set_env_var",
			mcp.WithDescription("Set one env var on a service, adding it or changing its value, and keep every other variable as it is. Prefer this to set_env_vars, which replaces the whole set: it needs no other value read or resent. Values are not echoed back."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("key", mcp.Required(), mcp.Description("Variable name")),
			mcp.WithString("value", mcp.Required(), mcp.Description("Its value, on one line; ${NAME} references another variable")),
			mcp.WithBoolean("build", mcp.Description("Set a build-time variable instead of a runtime one")),
		),
		s.handleSetEnvVar,
	)

	ms.AddTool(
		mcp.NewTool("delete_env_var",
			mcp.WithDescription("DESTRUCTIVE: remove one env var from a service and keep every other variable as it is. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("key", mcp.Required(), mcp.Description("Variable name")),
			mcp.WithBoolean("build", mcp.Description("Remove a build-time variable instead of a runtime one")),
		),
		s.handleDeleteEnvVar,
	)

	ms.AddTool(
		mcp.NewTool("rollback_deployment",
			mcp.WithDescription("Roll back a service to a previous deployment. Use list_deployments to find the deployment_id."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("deployment_id", mcp.Required(), mcp.Description("Deployment ID to roll back to")),
		),
		s.handleRollbackDeployment,
	)

	ms.AddTool(
		mcp.NewTool("deploy_service",
			mcp.WithDescription("Trigger a new deployment for a service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleDeployService,
	)

	ms.AddTool(
		mcp.NewTool("change_database_password",
			mcp.WithDescription("Give a database a new generated password, and give it to the services, jobs, variables and stacks that connect with the old one. Restarts the database and redeploys those services, so expect a short interruption. The answer lists what was updated and what is left to change by hand; it never holds the password."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Database service ID or name")),
		),
		s.handleChangeDatabasePassword,
	)

	ms.AddTool(
		mcp.NewTool("start_service",
			mcp.WithDescription("Start a stopped service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleStartService,
	)

	ms.AddTool(
		mcp.NewTool("stop_service",
			mcp.WithDescription("Stop a running service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleStopService,
	)

	ms.AddTool(
		mcp.NewTool("delete_service",
			mcp.WithDescription("DESTRUCTIVE — permanently delete a service and all deployment history. Confirm with the user before calling."+confirmsInProduction+" A service that is not a database goes without."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleDeleteService,
	)

	ms.AddTool(
		mcp.NewTool("update_build_config",
			mcp.WithDescription("Update the build configuration for a service (git repo, branch, builder, Dockerfile path, auto-deploy)."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("git_repo", mcp.Description("Git repository URL")),
			mcp.WithString("branch", mcp.Description("Git branch")),
			mcp.WithString("builder", mcp.Description("Builder: railpack (default), dockerfile, or image")),
			mcp.WithString("dockerfile_path", mcp.Description("Path to Dockerfile (default: Dockerfile)")),
			mcp.WithString("root_dir", mcp.Description("The app's folder in the repository, as apps/web; \".\" for the root")),
			mcp.WithBoolean("workspace_build", mcp.Description("With root_dir: build that app from the repository's root, for an app importing its JavaScript workspace's own packages. Give a build_command and start command narrowed to the app, as pnpm --filter web... run build")),
			mcp.WithBoolean("auto_deploy", mcp.Description("Auto-deploy on git push")),
		),
		s.handleUpdateBuildConfig,
	)

	ms.AddTool(
		mcp.NewTool("set_build_env_vars",
			mcp.WithDescription("Set build-time env vars for a service as KEY=VALUE lines. Replaces the existing set."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("build_env_vars", mcp.Required(), mcp.Description("Build env vars as KEY=VALUE lines")),
		),
		s.handleSetBuildEnvVars,
	)

	// ── Variable Groups ───────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_variable_group",
			mcp.WithDescription("Create a variable group in a project. Variable groups hold key/value pairs that can be attached to multiple services."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Group name")),
			mcp.WithString("description", mcp.Description("Optional description")),
		),
		s.handleCreateVariableGroup,
	)

	ms.AddTool(
		mcp.NewTool("update_variable_group",
			mcp.WithDescription("Rename or update the description of a variable group."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("group_id", mcp.Required(), mcp.Description("Variable group ID or name")),
			mcp.WithString("name", mcp.Description("New group name")),
			mcp.WithString("description", mcp.Description("New description")),
		),
		s.handleUpdateVariableGroup,
	)

	ms.AddTool(
		mcp.NewTool("delete_variable_group",
			mcp.WithDescription("DESTRUCTIVE — delete a variable group and all its items. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("group_id", mcp.Required(), mcp.Description("Variable group ID or name")),
		),
		s.handleDeleteVariableGroup,
	)

	ms.AddTool(
		mcp.NewTool("set_variable",
			mcp.WithDescription("Create or update a variable (key/value pair) in a variable group. Set is_secret=true for sensitive values."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("group_id", mcp.Required(), mcp.Description("Variable group ID or name")),
			mcp.WithString("key", mcp.Required(), mcp.Description("Variable key")),
			mcp.WithString("value", mcp.Required(), mcp.Description("Variable value")),
			mcp.WithBoolean("is_secret", mcp.Description("Mark value as secret (masked in UI)")),
		),
		s.handleSetVariable,
	)

	ms.AddTool(
		mcp.NewTool("delete_variable",
			mcp.WithDescription("DESTRUCTIVE — delete a variable from a variable group. Use get_variable_group to find the item ID. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("group_id", mcp.Required(), mcp.Description("Variable group ID or name")),
			mcp.WithString("item_id", mcp.Required(), mcp.Description("Variable item ID")),
		),
		s.handleDeleteVariable,
	)

	ms.AddTool(
		mcp.NewTool("attach_variable_group",
			mcp.WithDescription("Attach a variable group to a service so its variables are injected at runtime. A group another service publishes takes view on that service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("group_id", mcp.Required(), mcp.Description("Variable group ID or name")),
		),
		s.handleAttachVariableGroup,
	)

	ms.AddTool(
		mcp.NewTool("detach_variable_group",
			mcp.WithDescription("Detach a variable group from a service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("group_id", mcp.Required(), mcp.Description("Variable group ID or name")),
		),
		s.handleDetachVariableGroup,
	)

	// ── Stacks ────────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_stack",
			mcp.WithDescription("Create a new stack, either from an inline Docker Compose–style YAML spec or from a git repo the platform reads the compose file from. Secrets belong in variables, not in the spec."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Stack name")),
			mcp.WithString("spec", mcp.Description("Docker Compose–style YAML spec (optional, can apply later; leave out for a git-backed stack)")),
			mcp.WithString("variables", mcp.Description("Values the spec interpolates as ${NAME}, as KEY=VALUE lines. Write-only: no tool reads them back")),
			mcp.WithString("git_repo", mcp.Description("Repo the compose file is read from, e.g. https://github.com/owner/repo. Set it instead of spec to make the stack git-backed, then reconcile with sync_stack")),
			mcp.WithString("git_mode", mcp.Description("file = fetch the compose file only (default when git_repo is set), repo = clone the whole repo, needed when a service builds from source")),
			mcp.WithString("git_branch", mcp.Description("Branch to read (default main)")),
			mcp.WithString("git_path", mcp.Description("Path of the compose file in the repo (default docker-compose.yml)")),
			mcp.WithString("git_integration_id", mcp.Description("Git integration to authenticate with, for a private repo. Leave out for a public one")),
		),
		s.handleCreateStack,
	)

	ms.AddTool(
		mcp.NewTool("update_stack",
			mcp.WithDescription("Update a stack: its YAML spec, its variables, or its git source. Only what is sent changes; apply_stack or sync_stack then rolls it out."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("stack_id", mcp.Required(), mcp.Description("Stack ID or name")),
			mcp.WithString("spec", mcp.Description("New Docker Compose–style YAML spec")),
			mcp.WithString("variables", mcp.Description("Values the spec interpolates as ${NAME}, as KEY=VALUE lines. Replaces the whole set; write-only")),
			mcp.WithString("git_repo", mcp.Description("Repo the compose file is read from; empty string detaches the stack from git")),
			mcp.WithString("git_mode", mcp.Description("file = fetch the compose file only, repo = clone the whole repo")),
			mcp.WithString("git_branch", mcp.Description("Branch to read")),
			mcp.WithString("git_path", mcp.Description("Path of the compose file in the repo")),
			mcp.WithString("git_integration_id", mcp.Description("Git integration to authenticate with; empty string clears it")),
		),
		s.handleUpdateStack,
	)

	ms.AddTool(
		mcp.NewTool("apply_stack",
			mcp.WithDescription("Apply a stack, creating or updating its services from the stored spec."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("stack_id", mcp.Required(), mcp.Description("Stack ID or name")),
		),
		s.handleApplyStack,
	)

	ms.AddTool(
		mcp.NewTool("apply_manifest",
			mcp.WithDescription("Deploy a whole app in one call: upsert a stack from an inline Docker Compose manifest (with x-meshploy extensions) and reconcile it into live services. Idempotent — re-apply the same manifest to converge. This is the fastest path from an app spec to running services."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Stack name — the manifest is upserted under this name")),
			mcp.WithString("spec", mcp.Required(), mcp.Description("Docker Compose–style YAML with x-meshploy extensions")),
			mcp.WithString("variables", mcp.Description("Values the spec interpolates as ${NAME}, as KEY=VALUE lines. Put secrets here rather than in the spec; left out, the stack keeps the ones it has")),
			mcp.WithObject("files", mcp.Description("Contents of the files the manifest's configs and secrets name by file:, keyed by the path as written. The server cannot read them from anywhere else")),
		),
		s.handleApplyManifest,
	)

	ms.AddTool(
		mcp.NewTool("deploy_template",
			mcp.WithDescription("Deploy a one-click template into a project: it becomes a stack, its services are created and rolled out, and any service the template exposes gets a public route. Read get_template first to see which values it asks for."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("template_id", mcp.Required(), mcp.Description("Template ID, from list_templates")),
			mcp.WithString("prompt_values", mcp.Description("Values for the template's prompted variables, as KEY=VALUE lines. A variable the template generates is left out")),
			mcp.WithString("spec", mcp.Description("An edited version of the template's compose; left out, the template's own is used")),
		),
		s.handleDeployTemplate,
	)

	ms.AddTool(
		mcp.NewTool("delete_stack",
			mcp.WithDescription("DESTRUCTIVE — delete a stack and all its managed services. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("stack_id", mcp.Required(), mcp.Description("Stack ID or name")),
		),
		s.handleDeleteStack,
	)

	// ── Jobs ──────────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("trigger_job",
			mcp.WithDescription("Manually trigger a job run now."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("job_id", mcp.Required(), mcp.Description("Job ID or name")),
		),
		s.handleTriggerJob,
	)

	// ── Volumes ───────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_volume",
			mcp.WithDescription("Create a persistent volume."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Volume name")),
			mcp.WithString("storage_gb", mcp.Description("Storage size in GB (default: 5)")),
		),
		s.handleCreateVolume,
	)

	ms.AddTool(
		mcp.NewTool("attach_volume",
			mcp.WithDescription("Attach a volume to a service at a mount path."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("volume_id", mcp.Required(), mcp.Description("Volume ID or name")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID")),
			mcp.WithString("mount_path", mcp.Required(), mcp.Description("Absolute path inside the container, e.g. /data")),
		),
		s.handleAttachVolume,
	)

	ms.AddTool(
		mcp.NewTool("detach_volume",
			mcp.WithDescription("Detach a volume from its service. Use get_resource(type=volumes) to find the mount_id."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("volume_id", mcp.Required(), mcp.Description("Volume ID or name")),
			mcp.WithString("mount_id", mcp.Required(), mcp.Description("Mount ID from get_resource(type=volumes).mounts[].id")),
		),
		s.handleDetachVolume,
	)

	ms.AddTool(
		mcp.NewTool("delete_volume",
			mcp.WithDescription("DESTRUCTIVE — permanently delete a volume. The volume must not be attached. Confirm with the user before calling."+confirmsInProduction),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("volume_id", mcp.Required(), mcp.Description("Volume ID or name")),
		),
		s.handleDeleteVolume,
	)

	// ── Routes ────────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_route",
			mcp.WithDescription("Map a hostname to a service for incoming traffic, or redirect it to another route's hostname (www.example.com to example.com, an old domain to a new one). Give exactly one of service_id or redirect_to. Any other hostname gets no certificate until ownership is proved: the result's prove_ownership lists the DNS records for the user to add, then call verify_route_hostname. Its TXT record may be deleted once verified. Leading to a service of another project takes update on that service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("hostname", mcp.Required(), mcp.Description("Full hostname, e.g. app.example.com. One label under a verified domain, as list_domains shows them, is served at once")),
			mcp.WithString("service_id", mcp.Description("Service ID to route traffic to")),
			mcp.WithString("redirect_to", mcp.Description("Route to redirect to, by ID or by hostname of a route in this project. The path is kept. That route must not redirect itself")),
			mcp.WithNumber("redirect_code", mcp.Description("301 (permanent, the default) or 302 (temporary). Only with redirect_to")),
		),
		s.handleCreateRoute,
	)

	ms.AddTool(
		mcp.NewTool("delete_route",
			mcp.WithDescription("DESTRUCTIVE — remove a route. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("Route ID")),
		),
		s.handleDeleteRoute,
	)

	ms.AddTool(
		mcp.NewTool("pause_route",
			mcp.WithDescription("Take a route off the air and keep it: visitors get a 404 and no certificate is issued until publish_route. Takes effect within 30 seconds. Confirm with the user before pausing a live site."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("Route ID")),
		),
		s.handleSetRoutePublished(false),
	)

	ms.AddTool(
		mcp.NewTool("publish_route",
			mcp.WithDescription("Serve a paused route's hostname again. Takes effect within 30 seconds."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("Route ID")),
		),
		s.handleSetRoutePublished(true),
	)

	ms.AddTool(
		mcp.NewTool("verify_route_hostname",
			mcp.WithDescription("Check that the user has published the TXT record proving they own a route's custom hostname. Until it is found no certificate is issued and the route fails TLS. If it is not found yet, the error lists the records to add; DNS can take a few minutes to propagate, so tell the user and try again rather than retrying in a loop."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("Route ID or hostname")),
		),
		s.handleVerifyRouteHostname,
	)

	ms.AddTool(
		mcp.NewTool("pause_tcp_port",
			mcp.WithDescription("Close a published TCP port on the gateway and keep the route, so it can be reopened with reopen_tcp_port. Anything connected through it is refused. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("TCP route ID, from list_tcp_ports")),
		),
		s.handleSetTCPRoutePublished(false),
	)

	ms.AddTool(
		mcp.NewTool("reopen_tcp_port",
			mcp.WithDescription("Open a paused TCP port on the gateway again. The status is pending until the gateway reports it open."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("TCP route ID, from list_tcp_ports")),
		),
		s.handleSetTCPRoutePublished(true),
	)

	ms.AddTool(
		mcp.NewTool("publish_tcp_port",
			mcp.WithDescription("Publish a port on the gateway and forward it over the mesh, for a service that does not speak HTTP: Postgres, Redis and the like. Anything HTTP takes create_route instead, which gives it a hostname and TLS. A managed database must have mesh access before it can be published. Leading to a service of another project takes update on that service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("gateway_port", mcp.Required(), mcp.Description("The port the gateway listens on, which clients connect to. It cannot be one the gateway uses for itself")),
			mcp.WithString("service_id", mcp.Description("Service ID or name to forward to")),
			mcp.WithString("node_id", mcp.Description("Node ID or name to forward to instead, for something running outside Meshploy")),
			mcp.WithString("node_port", mcp.Description("The port on that node, with node_id")),
			mcp.WithString("allow_from", mcp.Description("Addresses or ranges allowed to connect, comma separated, e.g. 203.0.113.7,10.0.0.0/8. Left out, the port is open to the internet")),
		),
		s.handlePublishTCPPort,
	)

	ms.AddTool(
		mcp.NewTool("unpublish_tcp_port",
			mcp.WithDescription("DESTRUCTIVE — stop publishing a TCP port on the gateway. Anything connecting through it loses its route. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("route_id", mcp.Required(), mcp.Description("TCP route ID, from list_tcp_ports")),
		),
		s.handleUnpublishTCPPort,
	)

	// ── Jobs (extended) ───────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("create_job",
			mcp.WithDescription("Create a job. Set is_cron=true and schedule for recurring runs."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("name", mcp.Required(), mcp.Description("Job name")),
			mcp.WithString("image", mcp.Required(), mcp.Description("Container image")),
			mcp.WithString("command", mcp.Description("Command to run")),
			mcp.WithString("schedule", mcp.Description("Cron expression, e.g. 0 2 * * *")),
			mcp.WithBoolean("is_cron", mcp.Description("True for a cron job")),
		),
		s.handleCreateJob,
	)

	ms.AddTool(
		mcp.NewTool("delete_job",
			mcp.WithDescription("DESTRUCTIVE — permanently delete a job and its run history. Confirm with the user before calling."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("job_id", mcp.Required(), mcp.Description("Job ID or name")),
		),
		s.handleDeleteJob,
	)

	// ── Nodes ─────────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("delete_node",
			mcp.WithDescription("DESTRUCTIVE — remove a node from Headscale, K3s, and the database. Confirm with the user before calling. Refused to an app connected through OAuth."),
			mcp.WithString("node_id", mcp.Required(), mcp.Description("Node ID or name")),
		),
		s.handleDeleteNode,
	)
}

// ── Service handlers ──────────────────────────────────────────────────────────

func (s *srv) handleDeployService(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	d, err := s.c.Deploy(s.orgID, projectID, svc.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(map[string]string{"deployment_id": d.ID, "status": d.Status})
}

func (s *srv) handleChangeDatabasePassword(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, mcp.ParseString(req, "service_id", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	change, err := s.c.ChangeDatabasePassword(s.orgID, projectID, svc.ID, "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(change)
}

func (s *srv) handleStartService(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.StartService(s.orgID, projectID, svc.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("service %q starting", svc.Name)), nil
}

func (s *srv) handleStopService(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.StopService(s.orgID, projectID, svc.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("service %q stopped", svc.Name)), nil
}

func (s *srv) handleDeleteService(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteService(s.orgID, projectID, svc.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("service %q deleted", svc.Name)), nil
}

// ── Stack handlers ────────────────────────────────────────────────────────────

func (s *srv) handleCreateStack(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")
	spec := mcp.ParseString(req, "spec", "")

	if name == "" {
		return mcp.NewToolResultError("name is required"), nil
	}
	body := client.CreateStackBody{
		Name:      name,
		Spec:      spec,
		GitRepo:   mcp.ParseString(req, "git_repo", ""),
		GitMode:   mcp.ParseString(req, "git_mode", ""),
		GitBranch: mcp.ParseString(req, "git_branch", ""),
		GitPath:   mcp.ParseString(req, "git_path", ""),
	}
	if vars := mcp.ParseString(req, "variables", ""); vars != "" {
		parsed, err := client.ParseKeyValues(vars)
		if err != nil {
			return mcp.NewToolResultError("variables: " + err.Error()), nil
		}
		body.Variables = parsed
	}
	if id := mcp.ParseString(req, "git_integration_id", ""); id != "" {
		body.GitIntegrationID = &id
	}
	// A repo with no mode would be stored as an inline stack that never syncs.
	if body.GitRepo != "" && body.GitMode == "" {
		body.GitMode = "file"
	}
	st, err := s.c.CreateStack(s.orgID, projectID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPStack{ID: st.ID, Name: st.Name, Status: st.Status, Spec: st.Spec})
}

func (s *srv) handleUpdateStack(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	stackRef := mcp.ParseString(req, "stack_id", "")

	// Only what the caller sent changes: an argument left out keeps what the
	// stack has, so a variables-only update cannot wipe the spec.
	var body client.UpdateStackBody
	sent := false
	if spec, ok := argString(req, "spec"); ok {
		body.Spec, sent = &spec, true
	}
	if vars, ok := argString(req, "variables"); ok {
		parsed, err := client.ParseKeyValues(vars)
		if err != nil {
			return mcp.NewToolResultError("variables: " + err.Error()), nil
		}
		body.Variables, sent = parsed, true
	}
	for _, f := range []struct {
		key string
		dst **string
	}{
		{"git_repo", &body.GitRepo},
		{"git_mode", &body.GitMode},
		{"git_branch", &body.GitBranch},
		{"git_path", &body.GitPath},
		{"git_integration_id", &body.GitIntegrationID},
	} {
		if v, ok := argString(req, f.key); ok {
			val := v
			*f.dst, sent = &val, true
		}
	}
	// Detaching from git without saying so would leave a mode that syncs from
	// a repo the stack no longer has.
	if body.GitRepo != nil && *body.GitRepo == "" && body.GitMode == nil {
		raw := ""
		body.GitMode = &raw
	}
	if !sent {
		return mcp.NewToolResultError("nothing to update: send spec, variables or a git field"), nil
	}

	st, err := s.c.GetStackByName(s.orgID, projectID, stackRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	updated, err := s.c.UpdateStack(s.orgID, projectID, st.ID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPStack{ID: updated.ID, Name: updated.Name, Status: updated.Status, Spec: updated.Spec})
}

func (s *srv) handleApplyStack(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	stackRef := mcp.ParseString(req, "stack_id", "")

	st, err := s.c.GetStackByName(s.orgID, projectID, stackRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	result, err := s.c.ApplyStack(s.orgID, projectID, st.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(result)
}

func (s *srv) handleApplyManifest(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")
	spec := mcp.ParseString(req, "spec", "")

	m := client.ManifestBody{Name: name, Spec: spec}
	if vars := mcp.ParseString(req, "variables", ""); vars != "" {
		parsed, err := client.ParseKeyValues(vars)
		if err != nil {
			return mcp.NewToolResultError("variables: " + err.Error()), nil
		}
		m.Variables = parsed
	}
	for path, content := range mcp.ParseStringMap(req, "files", nil) {
		text, ok := content.(string)
		if !ok {
			return mcp.NewToolResultError(fmt.Sprintf("files[%q] must be the file's text", path)), nil
		}
		if m.Files == nil {
			m.Files = map[string]string{}
		}
		m.Files[path] = text
	}

	result, err := s.c.ApplyManifest(s.orgID, projectID, m)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(result)
}

func (s *srv) handleDeployTemplate(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	templateID := mcp.ParseString(req, "template_id", "")
	if templateID == "" {
		return mcp.NewToolResultError("template_id is required"), nil
	}
	body := client.DeployTemplateBody{Spec: mcp.ParseString(req, "spec", "")}
	if values := mcp.ParseString(req, "prompt_values", ""); values != "" {
		parsed, err := client.ParseKeyValues(values)
		if err != nil {
			return mcp.NewToolResultError("prompt_values: " + err.Error()), nil
		}
		body.PromptValues = parsed
	}
	st, err := s.c.DeployTemplate(s.orgID, projectID, templateID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPStack{ID: st.ID, Name: st.Name, Status: st.Status, Spec: st.Spec})
}

func (s *srv) handleDeleteStack(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	stackRef := mcp.ParseString(req, "stack_id", "")

	st, err := s.c.GetStackByName(s.orgID, projectID, stackRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteStack(s.orgID, projectID, st.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("stack %q deleted", st.Name)), nil
}

// ── Job handlers ──────────────────────────────────────────────────────────────

func (s *srv) handleTriggerJob(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	jobRef := mcp.ParseString(req, "job_id", "")

	j, err := s.c.GetJobByName(s.orgID, projectID, jobRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	run, err := s.c.TriggerJob(s.orgID, projectID, j.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(map[string]string{"run_id": run.ID, "status": run.Status})
}

// ── Volume handlers ───────────────────────────────────────────────────────────

func (s *srv) handleCreateVolume(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")
	storageStr := mcp.ParseString(req, "storage_gb", "5")

	if name == "" {
		return mcp.NewToolResultError("name is required"), nil
	}
	storageGB := 5
	fmt.Sscanf(storageStr, "%d", &storageGB)

	vol, err := s.c.CreateVolume(s.orgID, projectID, client.CreateVolumeBody{Name: name, StorageGB: storageGB})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPVolume{ID: vol.ID, Name: vol.Name, StorageGB: vol.StorageGB, Status: vol.Status})
}

func (s *srv) handleAttachVolume(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	volumeRef := mcp.ParseString(req, "volume_id", "")
	serviceID := mcp.ParseString(req, "service_id", "")
	mountPath := mcp.ParseString(req, "mount_path", "")

	vol, err := s.c.GetVolumeByName(s.orgID, projectID, volumeRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	mount, err := s.c.AttachVolume(s.orgID, projectID, vol.ID, client.AttachVolumeBody{
		ServiceID: serviceID,
		MountPath: mountPath,
	})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPMount{ID: mount.ID, ServiceID: mount.ServiceID, MountPath: mount.MountPath})
}

func (s *srv) handleDetachVolume(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	volumeRef := mcp.ParseString(req, "volume_id", "")
	mountID := mcp.ParseString(req, "mount_id", "")

	vol, err := s.c.GetVolumeByName(s.orgID, projectID, volumeRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DetachVolume(s.orgID, projectID, vol.ID, mountID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText("volume detached"), nil
}

func (s *srv) handleDeleteVolume(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	volumeRef := mcp.ParseString(req, "volume_id", "")

	vol, err := s.c.GetVolumeByName(s.orgID, projectID, volumeRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteVolume(s.orgID, projectID, vol.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("volume %q deleted", vol.Name)), nil
}

// ── Route handlers ────────────────────────────────────────────────────────────

func (s *srv) handlePublishTCPPort(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	gatewayPort, err := strconv.Atoi(mcp.ParseString(req, "gateway_port", ""))
	if err != nil || gatewayPort < 1 || gatewayPort > 65535 {
		return mcp.NewToolResultError("gateway_port must be a port between 1 and 65535"), nil
	}

	body := client.CreateTCPRouteBody{GatewayPort: gatewayPort}
	if allow := mcp.ParseString(req, "allow_from", ""); allow != "" {
		for _, c := range strings.Split(allow, ",") {
			if c = strings.TrimSpace(c); c != "" {
				body.AllowedCIDRs = append(body.AllowedCIDRs, c)
			}
		}
	}

	switch serviceRef, nodeRef := mcp.ParseString(req, "service_id", ""), mcp.ParseString(req, "node_id", ""); {
	case serviceRef != "":
		svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		body.ServiceID = &svc.ID
	case nodeRef != "":
		nodes, err := s.c.ListNodes(s.orgID)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		nodeID := ""
		for _, n := range nodes {
			if n.ID == nodeRef || n.Name == nodeRef || n.DisplayName == nodeRef || n.TailscaleIP == nodeRef {
				nodeID = n.ID
				break
			}
		}
		if nodeID == "" {
			return mcp.NewToolResultError(fmt.Sprintf("node %q not found", nodeRef)), nil
		}
		nodePort, err := strconv.Atoi(mcp.ParseString(req, "node_port", ""))
		if err != nil || nodePort < 1 || nodePort > 65535 {
			return mcp.NewToolResultError("node_port must be a port between 1 and 65535"), nil
		}
		body.NodeID, body.NodePort = &nodeID, &nodePort
	default:
		return mcp.NewToolResultError("a target is required: service_id or node_id"), nil
	}

	route, err := s.c.CreateTCPRoute(s.orgID, projectID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(toMCPTCPRoute(*route))
}

func (s *srv) handleUnpublishTCPPort(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	routeID := mcp.ParseString(req, "route_id", "")
	if err := s.c.DeleteTCPRoute(s.orgID, projectID, routeID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText("the gateway no longer publishes that port"), nil
}

func (s *srv) handleCreateRoute(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	hostname := mcp.ParseString(req, "hostname", "")
	serviceID := mcp.ParseString(req, "service_id", "")
	redirectTo := mcp.ParseString(req, "redirect_to", "")
	redirectCode := mcp.ParseInt(req, "redirect_code", 0)

	if hostname == "" {
		return mcp.NewToolResultError("hostname is required"), nil
	}
	if (serviceID == "") == (redirectTo == "") {
		return mcp.NewToolResultError("give exactly one of service_id or redirect_to"), nil
	}
	body := client.CreateRouteBody{Hostname: &hostname}
	if serviceID != "" {
		if redirectCode != 0 {
			return mcp.NewToolResultError("redirect_code goes with redirect_to"), nil
		}
		body.ServiceID = &serviceID
	} else {
		if redirectCode != 0 && redirectCode != 301 && redirectCode != 302 {
			return mcp.NewToolResultError("redirect_code is 301 or 302"), nil
		}
		target, err := s.redirectRouteID(projectID, redirectTo)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		body.RedirectRouteID = &target
		if redirectCode != 0 {
			body.RedirectCode = &redirectCode
		}
	}
	route, err := s.c.CreateRoute(s.orgID, projectID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(s.toMCPRoute(*route, ""))
}

// redirectRouteID resolves redirect_to: a hostname names a route in this
// project, and anything else is taken as a route ID, which the API checks
// belongs to the organisation.
func (s *srv) redirectRouteID(projectID, ref string) (string, error) {
	if r, err := s.c.FindRoute(s.orgID, projectID, ref); err == nil {
		return r.ID, nil
	}
	if strings.Contains(ref, ".") {
		return "", fmt.Errorf("no route for %s in this project; pass the route's ID to redirect to one in another project", ref)
	}
	return ref, nil
}

func (s *srv) handleSetRoutePublished(published bool) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		projectID := mcp.ParseString(req, "project_id", "")
		routeID := mcp.ParseString(req, "route_id", "")
		change := s.c.PauseRoute
		if published {
			change = s.c.PublishRoute
		}
		route, err := change(s.orgID, projectID, routeID)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(s.toMCPRoute(*route, ""))
	}
}

func (s *srv) handleSetTCPRoutePublished(published bool) func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		projectID := mcp.ParseString(req, "project_id", "")
		routeID := mcp.ParseString(req, "route_id", "")
		change := s.c.PauseTCPRoute
		if published {
			change = s.c.PublishTCPRoute
		}
		route, err := change(s.orgID, projectID, routeID)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(toMCPTCPRoute(*route))
	}
}

func (s *srv) handleDeleteRoute(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	routeID := mcp.ParseString(req, "route_id", "")

	if err := s.c.DeleteRoute(s.orgID, projectID, routeID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText("route deleted"), nil
}

// ── Project handlers ──────────────────────────────────────────────────────────

func (s *srv) handleCreateProject(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name := mcp.ParseString(req, "name", "")
	if name == "" {
		return mcp.NewToolResultError("name is required"), nil
	}
	var sandboxed *bool
	if _, sent := req.GetArguments()["sandboxed"]; sent {
		on := mcp.ParseBoolean(req, "sandboxed", false)
		sandboxed = &on
	}
	p, err := s.c.CreateProjectSandboxed(s.orgID, name, client.ProjectSlug(name), sandboxed)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPProject{ID: p.ID, Name: p.Name, Slug: p.Slug})
}

func (s *srv) handleDeleteProject(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectRef := mcp.ParseString(req, "project_id", "")
	p, err := s.c.GetProjectBySlugOrID(s.orgID, projectRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteProject(s.orgID, p.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("project %q deleted", p.Name)), nil
}

// ── Secret handlers ───────────────────────────────────────────────────────────

func (s *srv) handleSetSecret(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")
	value := mcp.ParseString(req, "value", "")

	if name == "" {
		return mcp.NewToolResultError("name is required"), nil
	}
	sec, err := s.c.SetSecret(s.orgID, projectID, name, value)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPSecret{ID: sec.ID, Name: sec.Name})
}

func (s *srv) handleDeleteSecret(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")

	secrets, err := s.c.ListSecrets(s.orgID, projectID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	for _, sec := range secrets {
		if sec.Name == name || sec.ID == name {
			if err := s.c.DeleteSecret(s.orgID, projectID, sec.ID); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(fmt.Sprintf("secret %q deleted", sec.Name)), nil
		}
	}
	return mcp.NewToolResultError("secret " + name + " not found"), nil
}

// ── Service env var + deployment handlers ─────────────────────────────────────

func (s *srv) handleSetEnvVars(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	envVars := mcp.ParseString(req, "env_vars", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.SetEnvVars(s.orgID, projectID, svc.ID, envVars); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("env vars updated for service %q", svc.Name)), nil
}

func (s *srv) handleRollbackDeployment(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	deploymentID := mcp.ParseString(req, "deployment_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	d, err := s.c.RollbackDeployment(s.orgID, projectID, svc.ID, deploymentID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(map[string]string{"deployment_id": d.ID, "status": d.Status})
}

// ── Job handlers (extended) ───────────────────────────────────────────────────

func (s *srv) handleCreateJob(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")
	image := mcp.ParseString(req, "image", "")
	command := mcp.ParseString(req, "command", "")
	schedule := mcp.ParseString(req, "schedule", "")
	isCron := mcp.ParseBoolean(req, "is_cron", false)

	if name == "" || image == "" {
		return mcp.NewToolResultError("name and image are required"), nil
	}
	j, err := s.c.CreateJob(s.orgID, projectID, client.CreateJobBody{
		Name:     name,
		Image:    image,
		Command:  command,
		Schedule: schedule,
		IsCron:   isCron,
	})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	lastRun := ""
	if j.LastRunAt != nil {
		lastRun = *j.LastRunAt
	}
	return jsonResult(MCPJob{ID: j.ID, Name: j.Name, Schedule: j.Schedule, Status: j.Status, LastRunAt: lastRun})
}

func (s *srv) handleDeleteJob(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	jobRef := mcp.ParseString(req, "job_id", "")

	j, err := s.c.GetJobByName(s.orgID, projectID, jobRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteJob(s.orgID, projectID, j.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("job %q deleted", j.Name)), nil
}

// ── Service create/update handlers ────────────────────────────────────────────

func (s *srv) handleCreateService(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")

	if name == "" {
		return mcp.NewToolResultError("name is required"), nil
	}

	body := client.CreateServiceBody{
		Name:           name,
		Image:          mcp.ParseString(req, "image", ""),
		Type:           mcp.ParseString(req, "type", ""),
		Engine:         mcp.ParseString(req, "engine", ""),
		Version:        mcp.ParseString(req, "version", ""),
		GitRepo:        mcp.ParseString(req, "git_repo", ""),
		Branch:         mcp.ParseString(req, "branch", ""),
		RootDir:        mcp.ParseString(req, "root_dir", ""),
		WorkspaceBuild: mcp.ParseBoolean(req, "workspace_build", false),
		BuildCommand:   mcp.ParseString(req, "build_command", ""),
		BuildEnvVars:   mcp.ParseString(req, "build_env_vars", ""),
		Builder:        mcp.ParseString(req, "builder", ""),
		EnvVars:        mcp.ParseString(req, "env_vars", ""),
		CPURequest:     mcp.ParseString(req, "cpu_request", ""),
		CPULimit:       mcp.ParseString(req, "cpu_limit", ""),
		MemoryRequest:  mcp.ParseString(req, "memory_request", ""),
		MemoryLimit:    mcp.ParseString(req, "memory_limit", ""),
	}
	replicasStr := mcp.ParseString(req, "replicas", "")
	if replicasStr != "" {
		fmt.Sscanf(replicasStr, "%d", &body.Replicas)
	}
	storageStr := mcp.ParseString(req, "storage_gb", "")
	if storageStr != "" {
		fmt.Sscanf(storageStr, "%d", &body.StorageGB)
	}

	svc, err := s.c.CreateService(s.orgID, projectID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPService{ID: svc.ID, Name: svc.Name, Type: svc.Type, Status: svc.Status, Image: svc.Image})
}

func (s *srv) handleUpdateService(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")

	existing, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	body := client.UpdateServiceBody{}
	if v := mcp.ParseString(req, "name", ""); v != "" {
		body.Name = &v
	}
	if v := mcp.ParseString(req, "image", ""); v != "" {
		body.Image = &v
	}
	if v := mcp.ParseString(req, "cpu_request", ""); v != "" {
		body.CPURequest = &v
	}
	if v := mcp.ParseString(req, "cpu_limit", ""); v != "" {
		body.CPULimit = &v
	}
	if v := mcp.ParseString(req, "memory_request", ""); v != "" {
		body.MemoryRequest = &v
	}
	if v := mcp.ParseString(req, "memory_limit", ""); v != "" {
		body.MemoryLimit = &v
	}
	if v := mcp.ParseString(req, "replicas", ""); v != "" {
		var r int
		fmt.Sscanf(v, "%d", &r)
		body.Replicas = &r
	}
	args := req.GetArguments()
	path := func(name string) *string {
		v := mcp.ParseString(req, name, "")
		if v == "" {
			return nil
		}
		if v == "none" {
			v = ""
		}
		return &v
	}
	number := func(name string) *int {
		if _, ok := args[name]; !ok {
			return nil
		}
		v := mcp.ParseInt(req, name, 0)
		return &v
	}
	body.ReadyPath, body.LivePath = path("ready_path"), path("live_path")
	body.ReadyPort, body.ReadyStartSecs = number("ready_port"), number("ready_start_secs")
	body.MaxConcurrent, body.MaxWaiting, body.MaxWaitSecs = number("max_concurrent"), number("max_waiting"), number("max_wait_secs")

	svc, err := s.c.UpdateService(s.orgID, projectID, existing.ID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPService{ID: svc.ID, Name: svc.Name, Type: svc.Type, Status: svc.Status, Image: svc.Image})
}

func (s *srv) handleUpdateBuildConfig(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	body := client.UpdateBuildConfigBody{}
	if v := mcp.ParseString(req, "git_repo", ""); v != "" {
		body.GitRepo = &v
	}
	if v := mcp.ParseString(req, "branch", ""); v != "" {
		body.Branch = &v
	}
	if v := mcp.ParseString(req, "builder", ""); v != "" {
		body.Builder = &v
	}
	if v := mcp.ParseString(req, "dockerfile_path", ""); v != "" {
		body.DockerfilePath = &v
	}
	if v := mcp.ParseString(req, "root_dir", ""); v != "" {
		body.RootDir = &v
	}
	if _, sent := req.GetArguments()["workspace_build"]; sent {
		v := mcp.ParseBoolean(req, "workspace_build", false)
		body.WorkspaceBuild = &v
	}
	// auto_deploy changes only when it is sent: a call that leaves it out
	// (changing the branch, say) must not turn deploy-on-push off.
	if _, sent := req.GetArguments()["auto_deploy"]; sent {
		autoDeploy := mcp.ParseBoolean(req, "auto_deploy", false)
		body.AutoDeploy = &autoDeploy
	}

	bc, err := s.c.UpdateBuildConfig(s.orgID, projectID, svc.ID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPBuildConfig{
		Builder:        bc.Builder,
		GitRepo:        bc.GitRepo,
		Branch:         bc.Branch,
		DockerfilePath: bc.DockerfilePath,
		RootDir:        bc.RootDir,
		AutoDeploy:     bc.AutoDeploy,
	})
}

func (s *srv) handleSetBuildEnvVars(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	buildEnvVars := mcp.ParseString(req, "build_env_vars", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.SetBuildEnvVars(s.orgID, projectID, svc.ID, buildEnvVars); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("build env vars updated for service %q", svc.Name)), nil
}

// ── Variable group handlers ────────────────────────────────────────────────────

func (s *srv) handleCreateVariableGroup(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	name := mcp.ParseString(req, "name", "")
	description := mcp.ParseString(req, "description", "")

	if name == "" {
		return mcp.NewToolResultError("name is required"), nil
	}
	g, err := s.c.CreateVariableGroup(s.orgID, projectID, client.CreateVariableGroupBody{Name: name, Description: description})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPVariableGroup{ID: g.ID, Name: g.Name, Description: g.Description})
}

func (s *srv) handleUpdateVariableGroup(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	groupRef := mcp.ParseString(req, "group_id", "")

	existing, err := s.c.GetVariableGroupByName(s.orgID, projectID, groupRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	body := client.UpdateVariableGroupBody{}
	if v := mcp.ParseString(req, "name", ""); v != "" {
		body.Name = &v
	}
	if v := mcp.ParseString(req, "description", ""); v != "" {
		body.Description = &v
	}

	g, err := s.c.UpdateVariableGroup(s.orgID, projectID, existing.ID, body)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPVariableGroup{ID: g.ID, Name: g.Name, Description: g.Description})
}

func (s *srv) handleDeleteVariableGroup(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	groupRef := mcp.ParseString(req, "group_id", "")

	g, err := s.c.GetVariableGroupByName(s.orgID, projectID, groupRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteVariableGroup(s.orgID, projectID, g.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("variable group %q deleted", g.Name)), nil
}

func (s *srv) handleSetVariable(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	groupRef := mcp.ParseString(req, "group_id", "")
	key := mcp.ParseString(req, "key", "")
	value := mcp.ParseString(req, "value", "")
	isSecret := mcp.ParseBoolean(req, "is_secret", false)

	if key == "" {
		return mcp.NewToolResultError("key is required"), nil
	}
	g, err := s.c.GetVariableGroupByName(s.orgID, projectID, groupRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	item, err := s.c.UpsertVariableItem(s.orgID, projectID, g.ID, client.UpsertVariableItemBody{
		Key:      key,
		Value:    value,
		IsSecret: isSecret,
	})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPVariableGroupItem{ID: item.ID, Key: item.Key, IsSecret: item.IsSecret})
}

func (s *srv) handleDeleteVariable(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	groupRef := mcp.ParseString(req, "group_id", "")
	itemID := mcp.ParseString(req, "item_id", "")

	g, err := s.c.GetVariableGroupByName(s.orgID, projectID, groupRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DeleteVariableItem(s.orgID, projectID, g.ID, itemID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText("variable deleted"), nil
}

func (s *srv) handleAttachVariableGroup(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	groupRef := mcp.ParseString(req, "group_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	g, err := s.c.GetVariableGroupByName(s.orgID, projectID, groupRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.AttachVariableGroup(s.orgID, projectID, svc.ID, g.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("variable group %q attached to service %q", g.Name, svc.Name)), nil
}

func (s *srv) handleDetachVariableGroup(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	groupRef := mcp.ParseString(req, "group_id", "")

	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	g, err := s.c.GetVariableGroupByName(s.orgID, projectID, groupRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.c.DetachVariableGroup(s.orgID, projectID, svc.ID, g.ID); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("variable group %q detached from service %q", g.Name, svc.Name)), nil
}

// ── Node handlers ─────────────────────────────────────────────────────────────

func (s *srv) handleDeleteNode(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	nodeRef := mcp.ParseString(req, "node_id", "")

	nodes, err := s.c.ListNodes(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	for _, n := range nodes {
		if n.ID == nodeRef || n.Name == nodeRef || n.DisplayName == nodeRef {
			res, err := s.c.DeleteNode(s.orgID, n.ID)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if !res.Removed {
				return mcp.NewToolResultText(fmt.Sprintf("node %q is waiting to be removed: %s; Meshploy retries every minute and removes it once Headscale drops its peer", n.Label(), res.Error)), nil
			}
			return mcp.NewToolResultText(fmt.Sprintf("node %q deleted", n.Label())), nil
		}
	}
	return mcp.NewToolResultError("node " + nodeRef + " not found"), nil
}

func (s *srv) handleVerifyRouteHostname(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	ref := mcp.ParseString(req, "route_id", "")
	route, err := s.c.FindRoute(s.orgID, projectID, ref)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if !route.NeedsOwnershipProof() {
		// A subdomain of a base domain was proved with the zone, and a verified
		// hostname stays verified: nothing to check.
		return jsonResult(s.toMCPRoute(*route, ""))
	}
	verified, err := s.c.VerifyRouteHostname(s.orgID, projectID, route.ID)
	if err != nil {
		// The check can issue a token the route never had; read it back so the
		// records named are the ones that will be looked for.
		if fresh, ferr := s.c.FindRoute(s.orgID, projectID, route.ID); ferr == nil {
			route = fresh
		}
		records := s.toMCPRoute(*route, "").ProveOwnership
		lines := make([]string, 0, len(records))
		for _, r := range records {
			lines = append(lines, fmt.Sprintf("%s %s %s", r.Name, r.Type, r.Value))
		}
		return mcp.NewToolResultError(fmt.Sprintf("%v. Records to add at the DNS provider for %s:\n%s",
			err, route.Hostname, strings.Join(lines, "\n"))), nil
	}
	return jsonResult(s.toMCPRoute(*verified, ""))
}

// toMCPRoute is how every tool reports a route, so an agent always learns
// whether a custom hostname still needs proving, and what to add if it does.
// publicIP is looked up when empty and a proof is needed.
func (s *srv) toMCPRoute(r client.Route, publicIP string) MCPRoute {
	out := MCPRoute{
		ID: r.ID, Hostname: r.Hostname, Target: r.Target(), Published: r.Published, Zone: r.Zone, SharedFrom: r.SharedFrom,
		CustomHostname:    r.IsCustomHostname(),
		OwnershipVerified: !r.NeedsOwnershipProof(),
	}
	if r.ShareOwnerID != nil {
		out.ShareOwnerID = *r.ShareOwnerID
	}
	if r.ShareExpiresAt != nil {
		out.ShareExpiresAt = *r.ShareExpiresAt
	}
	if t := r.Main(); t != nil {
		out.Port = t.TargetPort
		if t.ServiceID != nil {
			out.ServiceID = *t.ServiceID
		}
		if t.RedirectRouteID != nil {
			out.RedirectRouteID = *t.RedirectRouteID
		}
	}
	if r.NeedsOwnershipProof() {
		if publicIP == "" {
			publicIP = s.c.GatewayPublicIP(s.orgID)
		}
		if publicIP == "" {
			publicIP = "<gateway public IP>"
		}
		if r.CustomDomainVerifyToken != "" {
			out.ProveOwnership = append(out.ProveOwnership,
				MCPDNSRecord{Name: r.VerifyRecordName(), Type: "TXT", Value: r.CustomDomainVerifyToken})
		}
		out.ProveOwnership = append(out.ProveOwnership, MCPDNSRecord{Name: r.Hostname, Type: "A", Value: publicIP})
	}
	return out
}
