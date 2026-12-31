import { apiFetch } from "./core"

export interface ApiServicePort {
  id: string
  service_id: string
  name: string
  port: number
  is_http: boolean
  is_primary: boolean
  is_public: boolean
  node_port: number
}

export interface ApiService {
  id: string
  name: string
  /** Run through the image's /bin/sh at start; absent = the image's own command. */
  start_command?: string
  /** The Kubernetes object's name, and so the hostname other workloads resolve.
   *  Derived from the name when the service is created and fixed thereafter, so
   *  "docai_db" answers to "docai-db". Absent on services created before the
   *  column existed, where the name slugified is the same thing. */
  slug?: string
  project_id: string
  node_id: string | null
  stack_id: string | null
  /** On a single service's read: what you may do to it, as the server checks it. */
  can?: ("view" | "deploy" | "create" | "update" | "delete")[]
  /** On a single service's read: whether you may add a route to it (created in the project). */
  can_route?: boolean
  /** On a single service's read: its stack's name, for someone who may not open the stack. */
  stack_name?: string
  type: "application" | "database"
  status: "running" | "stopped" | "deploying" | "failed" | "completed"
  /** Runs to completion as a Job on each deploy, rather than kept up. */
  run_once?: boolean
  /** Further names it answers to inside the cluster: compose container_name and network aliases. */
  dns_aliases?: string[]
  image: string
  pull_registry_integration_id: string | null
  ports: ApiServicePort[]
  replicas: number
  cpu_request: string
  cpu_limit: string
  memory_request: string
  memory_limit: string
  /** Asked over HTTP before it gets requests; absent when it has no ready check. */
  ready_path?: string
  ready_port?: number
  ready_start_secs?: number
  /** Restarts it when it stops answering. */
  live_path?: string
  /** Requests it takes at once through its routes; absent for any number. */
  max_concurrent?: number
  max_waiting?: number
  max_wait_secs?: number
  /** Null when it has never deployed: there is nothing to start yet. */
  deployed_at: string | null
  /** Its latest deployment failed: it runs what it ran before, not the latest build. */
  latest_deploy_failed?: boolean
  created_at: string
  updated_at: string
}

export interface ApiDeployment {
  id: string
  service_id: string
  status: "pending" | "building" | "deploying" | "running" | "success" | "failed"
  image: string
  build_job_name: string
  log: string
  /** Where the image came from: built here, or moved here from another level. */
  source?: "build" | "promotion" | "bring_down" | "rollback" | "image" | "redeploy" | "password" | ""
  source_branch?: string
  source_commit?: string
  source_commit_message?: string
  from_level?: string
  /** When its image was removed from the registry, to keep the service's images to its limit: it cannot be rolled back to. */
  image_removed_at?: string | null
  deployed_at: string | null
  created_at: string
  updated_at: string
}

export interface ApiPodInfo {
  name: string
  phase: string
  ready: boolean
  restarts: number
  node_name: string
  started_at: string
  /** Why the container last stopped (OOMKilled, Error, ...), its exit code and when. */
  last_reason?: string
  last_exit_code?: number
  last_finished_at?: string
  /** Why it is not running now (CrashLoopBackOff, ImagePullBackOff, ...). */
  waiting_reason?: string
  memory_limit?: string
  /** "gvisor" for a sandboxed pod; absent on the host's kernel. */
  runtime_class?: string
}

/** Why a service is not staying up, read from its pods; absent when it is fine. */
export interface ApiTrouble {
  kind: "out_of_memory" | "crashing" | "image_pull" | "cannot_start" | "cpu_unsupported"
  restarts: number
  last_at?: string
  exit_code?: number
  message?: string
  memory_limit?: string
}

/**
 * Advice about a service from what its last build found out about the app,
 * set against how it is configured, with the fixes. Gone once the
 * configuration no longer matches it, or once dismissed.
 */
export interface ApiHint {
  kind: "start_command" | "memory" | "port" | "security"
  title: string
  detail: string
  fixes?: ApiHintFix[]
  /** The build the advice comes from, when it comes from one. */
  deployment_id?: string
  /** A security hint's: how bad the hole is, and where it is described. It cannot be dismissed. */
  severity?: "critical" | "high"
  link?: string
}

export interface ApiHintFix {
  /** What taking it changes: the start command, the memory limit, the primary port, or the builder. */
  action: "start_command" | "memory" | "port" | "builder"
  label: string
  value: string
}

export interface ApiPodMetrics {
  pod_name: string
  cpu_millis: number
  memory_mib: number
}

export interface ApiDatabaseConfig {
  id: string
  service_id: string
  engine: "postgres" | "mysql" | "redis" | "mongodb" | "dragonfly" | "clickhouse"
  version: string
  storage_gb: number
  slug: string
  db_name: string
  db_user: string
  db_password: string
  mesh_exposed: boolean
  node_port: number
  /** True when the cluster binds NodePorts to the mesh range alone. */
  nodeport_mesh_only: boolean
  /** True when db_password was left out: the caller may see this database but not change it. */
  password_hidden?: boolean
}

/** Something that connects with a database's password, or a place it is written. */
export interface ApiPasswordHolder {
  kind: "service" | "job" | "variable_group" | "config_file" | "stack"
  name: string
  level: string
  /** Why it is left to a person. */
  note?: string
}

export interface ApiPasswordUses {
  updated: ApiPasswordHolder[]
  by_hand: ApiPasswordHolder[]
}

export interface ApiSchemaColumn {
  name: string
  data_type: string
  nullable: boolean
}

export interface ApiSchemaTable {
  name: string
  columns: ApiSchemaColumn[]
}

export interface ApiQueryResult {
  columns: string[]
  rows: string[][]
  count: number
}

export interface ApiBuildConfig {
  id: string
  service_id: string
  builder: "railpack" | "dockerfile" | "image"
  git_repo: string
  branch: string
  /** The uploaded folder, when the service is built from one: built while git_repo is empty. */
  upload_digest?: string
  upload_name?: string
  upload_size?: number
  upload_files?: number
  uploaded_at?: string | null
  dockerfile_path: string
  /** The app's folder in the repository; "." is its root. */
  root_dir?: string
  workspace_build?: boolean
  /** Replaces the builder's install step (Railpack); empty = Railpack's own. */
  install_command?: string
  /** Replaces the builder's build step (Railpack); empty = Railpack's own. */
  build_command?: string
  registry_integration_id: string | null
  git_integration_id: string | null
  builder_node: string
  builder_cpu_request: string
  builder_memory_request: string
  builder_cpu_limit: string
  builder_memory_limit: string
  last_built_image: string
  last_built_at: string | null
  /** true: keeps the images of its last image_retention deployments; false: every image. Any image still kept can be rolled back to. */
  rollback_enabled: boolean
  image_retention: number
  /** How many images its deployments still have in the registry. */
  images_kept?: number
  /** The repository's page on its provider, for a build from a repository. */
  repo_url?: string
  auto_deploy: boolean
  /** Deploy on push only when one of these paths changed. Empty = every push. */
  watch_paths: string[]
  deploy_token: string
  /** When the deploy webhook was last called, and through which host: set by the API on each authenticated call. */
  deploy_hook_host?: string
  deploy_hook_called_at?: string | null
  created_at: string
  updated_at: string
}

export interface PortBody {
  name: string
  port: number
  is_http: boolean
  is_primary: boolean
  is_public: boolean
}

export interface CreateServiceBody {
  ports?: PortBody[]
  name: string
  image?: string
  node_id?: string
  replicas?: number
  cpu_request?: string
  cpu_limit?: string
  memory_request?: string
  memory_limit?: string
  env_vars?: string
  // Build config - a BuildConfig row is created server-side when git_repo is set
  git_integration_id?: string
  git_repo?: string
  /** The app's folder in the repository; empty is its root. */
  root_dir?: string
  /** Build root_dir's app from the repository's root, for one using its workspace's packages. */
  workspace_build?: boolean
  build_env_vars?: string
  watch_paths?: string[]
  /** Built from a folder sent to .../source afterwards, not a repository. */
  from_upload?: boolean
  branch?: string
  builder?: "railpack" | "dockerfile"
  dockerfile_path?: string
  /** Replaces the builder's install step (Railpack); empty = Railpack's own. */
  install_command?: string
  /** Replaces the builder's build step (Railpack); empty = Railpack's own. */
  build_command?: string
  /** Run through the image's /bin/sh at start; empty = the image's own. */
  start_command?: string
  registry_integration_id?: string
  builder_node?: string          // "" = auto-schedule
  builder_cpu_request?: string   // "" = default (1000m)
  builder_memory_request?: string // "" = default (1Gi)
  builder_cpu_limit?: string      // "" = no cap
  builder_memory_limit?: string   // "" = 4Gi, or the request when larger
  // Database-specific fields
  type?: "application" | "database"
  engine?: "postgres" | "mysql" | "redis" | "mongodb" | "dragonfly" | "clickhouse"
  version?: string
  storage_gb?: number
  db_name?: string
  db_user?: string
  db_password?: string
  pull_registry_integration_id?: string
}

export interface UpdateServiceBody {
  name?: string
  image?: string
  node_id?: string     // "" = auto-schedule, UUID = pin to node
  replicas?: number
  cpu_request?: string
  cpu_limit?: string
  memory_request?: string
  memory_limit?: string
  env_vars?: string
  ports?: PortBody[]   // replaces all ports when set
  pull_registry_integration_id?: string  // "" = clear (public image), UUID = set
  start_command?: string // "" = the image's own
  ready_path?: string // "" = no ready check
  ready_port?: number // 0 = the primary port
  ready_start_secs?: number // 0 = a minute
  live_path?: string
  max_concurrent?: number // 0 = any number
  max_waiting?: number
  max_wait_secs?: number
}

export interface UpdateBuildConfigBody {
  git_repo?: string
  branch?: string
  builder?: "railpack" | "dockerfile"
  dockerfile_path?: string
  /** Replaces the builder's install step (Railpack); empty = Railpack's own. */
  install_command?: string
  /** Replaces the builder's build step (Railpack); empty = Railpack's own. */
  build_command?: string
  registry_integration_id?: string  // "" = clear
  build_env_vars?: string           // nil = no change; "" = clear
  git_integration_id?: string
  builder_node?: string             // "" = auto-schedule, node name = pin
  builder_cpu_request?: string      // "" = default (1000m)
  builder_memory_request?: string   // "" = default (1Gi)
  builder_cpu_limit?: string        // "" = no cap
  builder_memory_limit?: string     // "" = 4Gi, or the request when larger
  rollback_enabled?: boolean
  image_retention?: number
  auto_deploy?: boolean
  watch_paths?: string[]
  /** The app's folder in the repository; "" or "." is its root. */
  root_dir?: string
  workspace_build?: boolean
}

/** A folder the API stored as a service's source. */
export interface ApiUploadedSource {
  digest: string
  name: string
  size: number
  files: number
  uploaded_at: string
}

export const services = {
  /** Sends a packed folder (a tar.gz) as the service's source; deploys it when asked. */
  uploadSource: (orgId: string, projectId: string, serviceId: string, archive: Blob, name: string, deploy: boolean, token: string) =>
    apiFetch<{ source: ApiUploadedSource; deployment?: ApiDeployment }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/source?name=${encodeURIComponent(name)}${deploy ? "&deploy=true" : ""}`,
      { method: "POST", body: archive, headers: { "Content-Type": "application/gzip" } },
      token
    ),

  list: (orgId: string, projectId: string, token: string) =>
    apiFetch<ApiService[]>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services`,
      {},
      token
    ),

  get: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiService>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}`,
      {},
      token
    ),

  create: (orgId: string, projectId: string, body: CreateServiceBody, token: string) =>
    apiFetch<ApiService>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services`,
      { method: "POST", body: JSON.stringify(body) },
      token
    ),

  update: (orgId: string, projectId: string, serviceId: string, body: UpdateServiceBody, token: string) =>
    apiFetch<ApiService>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}`,
      { method: "PATCH", body: JSON.stringify(body) },
      token
    ),

  getEnvVars: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<{ env_vars: string }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/env-vars`,
      {},
      token
    ),

  /** Services and jobs, at any level, whose variables come from this service today. */
  dependents: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<{ kind: "service" | "job"; name: string; level: string }[]>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/dependents`,
      {},
      token
    ),

  /** Runs the current image again, without building. */
  redeploy: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiDeployment>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/redeploy`,
      { method: "POST" },
      token
    ),

  delete: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}`,
      { method: "DELETE" },
      token
    ),

  start: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiService>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/start`,
      { method: "POST" },
      token
    ),

  stop: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiService>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/stop`,
      { method: "POST" },
      token
    ),

  /** Sets one kind of build hint aside for the service, for everyone. */
  /** What to know before deploying it: whether there is memory for it. */
  deployCheck: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<{ notes: { kind: "no_room" | "tight"; message: string }[] }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deploy-check`, {}, token
    ),

  dismissHint: (orgId: string, projectId: string, serviceId: string, kind: ApiHint["kind"], token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/hints/${kind}/dismiss`,
      { method: "POST" },
      token
    ),

  getDatabaseConfig: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiDatabaseConfig>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/database-config`,
      {},
      token
    ),

  updateDatabaseConfig: (
    orgId: string,
    projectId: string,
    serviceId: string,
    body: { mesh_exposed?: boolean; node_port?: number },
    token: string
  ) =>
    apiFetch<ApiDatabaseConfig>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/database-config`,
      { method: "PATCH", body: JSON.stringify(body) },
      token
    ),

  /** What a new password for the database would reach. */
  databasePasswordUses: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiPasswordUses>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/database-password/uses`,
      {},
      token
    ),

  /** Changes a database's password; an empty one is generated. The answer never holds it. */
  changeDatabasePassword: (orgId: string, projectId: string, serviceId: string, password: string, token: string) =>
    apiFetch<{ deployment?: ApiDeployment; uses: ApiPasswordUses }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/database-password`,
      { method: "POST", body: JSON.stringify(password ? { password } : {}) },
      token
    ),

  reset: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiDeployment>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/reset`,
      { method: "POST" },
      token
    ),

  dbSchema: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiSchemaTable[]>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/db/schema`,
      {},
      token
    ),

  dbQuery: (orgId: string, projectId: string, serviceId: string, query: string, readOnly: boolean, token: string) =>
    apiFetch<ApiQueryResult>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/db/query`,
      { method: "POST", body: JSON.stringify({ query, read_only: readOnly }) },
      token
    ),

  listPods: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiPodInfo[]>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/pods`,
      {},
      token
    ),

  getPodMetrics: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiPodMetrics[]>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/pods/metrics`,
      {},
      token
    ),
}

/** A level's services that keep every image they build, made before keeping the last three was the default. */
export interface ApiImageRetention {
  services: { id: string; name: string; images_kept: number }[]
  /** How many each would keep. */
  keep: number
}

export const imageRetention = {
  list: (orgId: string, projectId: string, token: string) =>
    apiFetch<ApiImageRetention>(`/api/v1/orgs/${orgId}/projects/${projectId}/image-retention`, {}, token),
  /** Keeps each one's last images and removes the rest now. */
  keepLast: (orgId: string, projectId: string, token: string) =>
    apiFetch<ApiImageRetention>(`/api/v1/orgs/${orgId}/projects/${projectId}/image-retention`, { method: "POST" }, token),
}

export const buildConfigs = {
  get: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiBuildConfig>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/build-config`,
      {},
      token
    ),

  update: (orgId: string, projectId: string, serviceId: string, body: UpdateBuildConfigBody, token: string) =>
    apiFetch<ApiBuildConfig>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/build-config`,
      { method: "PATCH", body: JSON.stringify(body) },
      token
    ),

  getBuildEnvVars: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<{ build_env_vars: string }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/build-config/env-vars`,
      {},
      token
    ),

  putBuildEnvVars: (orgId: string, projectId: string, serviceId: string, buildEnvVars: string, token: string) =>
    apiFetch<{ build_env_vars: string }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/build-config/env-vars`,
      { method: "PUT", body: JSON.stringify({ build_env_vars: buildEnvVars }) },
      token
    ),

  regenerateDeployToken: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiBuildConfig>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/build-config/deploy-token`,
      { method: "POST" },
      token
    ),
}

/** One thing that ran: a deployment or a job run. Carries enough of what it ran
 *  for and where that lives to be read and linked without asking for either. */
export interface ApiActivityEntry {
  kind: "deployment" | "job_run"
  id: string
  /** The record's own status. A deployment's and a job run's vocabularies
   *  overlap on success and failed and differ elsewhere, so read it by kind. */
  status: string
  /** The image a deployment used, or a job's schedule. */
  detail?: string
  created_at: string
  finished_at?: string | null
  resource_id: string
  resource_name: string
  resource_type: "application" | "database" | "job"
  project_id: string
  project_name: string
  /** The environment level it happened in; absent in production. */
  level?: string
  /** Where a deployment's image came from, as the deployment records it. */
  source?: string
  source_branch?: string
  source_commit?: string
  source_commit_message?: string
  from_level?: string
}

/** One thing on the overview that needs someone; kind decides where it links. */
export interface ApiAttentionItem {
  kind:
    | "service_failed" | "database_failed" | "deploy_failed" | "job_failed"
    | "backup_missing" | "backup_failed" | "node_offline" | "domain_unverified"
    | "former_primary" | "promotion_waiting" | "hotfix_running" | "node_disk" | "orphans" | "service_trouble" | "service_hints"
    | "gateway_builds" | "node_joined"
  severity: "critical" | "warning" | "info"
  title: string
  detail?: string
  project_id?: string
  service_id?: string
  deployment_id?: string
  job_id?: string
  node_id?: string
  domain_id?: string
}

export interface ApiOverview {
  attention: ApiAttentionItem[]
  /** Each count broken down across every level the caller can see. */
  stats: Record<string, Record<string, number>>
  delivery: ApiDelivery
}

/** How the workspace ships over the last 14 days. A number with nothing to measure it from is absent, not zero. */
export interface ApiDelivery {
  days: { date: string; deployed: number; deploy_failed: number; jobs_succeeded: number; jobs_failed: number }[]
  /** Successful deploys to production. */
  deploys_per_week: number
  /** Share of production deploys that failed, 0-1. */
  change_failure_rate?: number
  /** Median from a failed production deploy to the next good one of that service. */
  recovery_seconds?: number
  /** Median from an image's build in a lower level to its promotion reaching production. */
  promotion_seconds?: number
  /** Each project's deploys per day, every level together. */
  projects: Record<string, number[]>
}

export const deployments = {
  list: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiDeployment[]>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments`,
      {},
      token
    ),

  trigger: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiDeployment>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments`,
      { method: "POST" },
      token
    ),

  get: (orgId: string, projectId: string, serviceId: string, deploymentId: string, token: string) =>
    apiFetch<ApiDeployment>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments/${deploymentId}`,
      {},
      token
    ),

  cancel: (orgId: string, projectId: string, serviceId: string, deploymentId: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments/${deploymentId}`,
      { method: "DELETE" },
      token
    ),

  deleteRecord: (orgId: string, projectId: string, serviceId: string, deploymentId: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments/${deploymentId}/record`,
      { method: "DELETE" },
      token
    ),

  rollback: (orgId: string, projectId: string, serviceId: string, deploymentId: string, token: string) =>
    apiFetch<ApiDeployment>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments/${deploymentId}/rollback`,
      { method: "POST" },
      token
    ),

  retry: (orgId: string, projectId: string, serviceId: string, deploymentId: string, token: string) =>
    apiFetch<ApiDeployment>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/services/${serviceId}/deployments/${deploymentId}/retry`,
      { method: "POST" },
      token
    ),
}

/** What ran lately across the workspace: deployments and job runs, interleaved
 *  and scoped server-side to the projects the caller can see. */
export const activity = {
  recent: (orgId: string, token: string, limit = 8) =>
    apiFetch<ApiActivityEntry[]>(`/api/v1/orgs/${orgId}/activity?limit=${limit}`, {}, token),
  overview: (orgId: string, token: string) =>
    apiFetch<ApiOverview>(`/api/v1/orgs/${orgId}/overview`, {}, token),
}
