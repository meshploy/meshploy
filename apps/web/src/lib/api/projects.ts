import type { Project } from "@/types"
import { apiFetch } from "./core"

/** A project's sandboxing: on, and whether a rule requires it, with why. */
export interface ApiSandboxState {
  on: boolean
  required: boolean
  why?: string
}

export interface ApiProject {
  id: string
  name: string
  slug: string
  organization_id: string
  /** Exempt from the organization's network isolation: any pod in the cluster may reach it. */
  network_open?: boolean
  /** Its pods run on gVisor instead of the host's kernel. */
  sandboxed?: boolean
  created_at: string
  updated_at: string
  // Resource counts - embedded by the list endpoint (single SQL aggregation).
  services_count: number
  databases_count: number
  routes_count: number
  /** Variable groups, as the Variables tab lists them. */
  variables_count: number
  jobs_count: number
  stacks_count: number
  volumes_count: number
  config_files_count: number
  models_count?: number
  /** You were granted things inside this project, not the project: the counts are of those alone. */
  limited?: boolean
  /** On a single project's read: what you may do to the project itself, as the server checks it. */
  can?: ("view" | "deploy" | "create" | "update" | "delete")[] | null
  /** What you may do to what is in this level: more than can, when given production alone. */
  can_inside?: ("view" | "deploy" | "create" | "update" | "delete")[] | null
  /** Each count broken down, on a single project's read: services by status, routes by kind, and so on. */
  stats?: Record<string, Record<string, number>>
  /** On the list: the project's levels below production, highest first. */
  levels?: { project_id: string; name: string; level: number }[]
  /** Set on an environment level: the project it is a level of. */
  parent_project_id?: string | null
  /** "production" on a project itself. */
  env_name?: string
  /** 0 is production; each level below counts up. */
  env_level?: number
  /** Set on a pull request's preview: the level it copies. It is no step of the chain. */
  preview_of?: string | null
}

/** One level of a project, production first. */
export interface EnvironmentLevel {
  project_id: string
  name: string
  level: number
  namespace: string
  production: boolean
  services_count: number
  databases_count: number
}

function parseTimestamp(s: string | null | undefined): Date | null {
  if (!s) return null
  const d = new Date(s)
  if (d.getFullYear() <= 1) return null
  return d
}

/** One service at one level, as the board shows it. */
export interface BoardCell {
  level_id: string
  lineage_id: string
  service_id: string
  service_name: string
  type: "application" | "database"
  status: string
  image: string
  deployed_at?: string | null
  /** A database whose last backup succeeded, which a level's own copy can be cloned from. */
  has_backup?: boolean
  /** How the running image got here, looked through redeploys and rollbacks: build or image when made here. */
  arrival?: "build" | "image" | "promotion" | "bring_down" | ""
  /** When the running image was built, wherever that was: what Promote compares. */
  image_built_at?: string | null
  /** Why the service is not staying up, when it is not. */
  trouble?: import("./services").ApiTrouble
  /** Public addresses at this level, live ones first. */
  routes?: { hostname: string; live: boolean }[]
  /** Where the image came from: built here, or moved here from another level. */
  source?: "build" | "promotion" | "bring_down" | "rollback" | "image" | "redeploy" | "password" | ""
  source_branch?: string
  source_commit?: string
  source_commit_message?: string
  from_level?: string
  /** The branch a service built from a repository builds; absent for an image or an uploaded folder. */
  branch?: string
}

export interface BoardGroup {
  id: string
  name: string
  /** Level project IDs, from the level the group enters at up to production. */
  path: string[]
  cells: BoardCell[]
  /** Made by copying one service into a level; another group can absorb it. */
  single?: boolean
}

export interface Board {
  levels: EnvironmentLevel[]
  groups: BoardGroup[]
  /** Services in no group, which do not move between levels. */
  ungrouped: BoardCell[]
}

export interface Promotion {
  service_name: string
  from_service_id: string
  to_service_id: string
  image: string
  created_there: boolean
}

/** Why Promote left a service where it was. */
export type SkipReason = "unchanged" | "older" | "never_built" | "not_here" | "from_below"

export interface PromoteResult {
  promoted: Promotion[]
  skipped: { service_name: string; reason: SkipReason; detail?: string }[]
}

/** What the Promote dialog says about one service before it moves. */
export interface PreflightNote {
  service_name: string
  /** The target has no copy yet: promoting creates one, with the source's own variables as they are. */
  new_there: boolean
  own_variables: number
  /** What the target needs first, when the service's variables would come from below it. */
  blocked?: string
  /** Which models the target reads other files of: promoting moves the image, not the models. */
  models?: string[]
}

export function toProject(p: ApiProject): Project {
  return {
    id: p.id,
    name: p.name,
    slug: p.slug,
    organizationId: p.organization_id,
    servicesCount: p.services_count ?? 0,
    databasesCount: p.databases_count ?? 0,
    routesCount: p.routes_count ?? 0,
    variablesCount: p.variables_count ?? 0,
    jobsCount: p.jobs_count ?? 0,
    stacksCount: p.stacks_count ?? 0,
    volumesCount: p.volumes_count ?? 0,
    configFilesCount: p.config_files_count ?? 0,
    modelsCount: p.models_count ?? 0,
    levels: (p.levels ?? []).map((l) => ({ id: l.project_id, name: l.name, level: l.level })),
    createdAt: parseTimestamp(p.created_at) ?? new Date(p.created_at),
  }
}

export const projects = {
  list: (orgId: string, token: string, opts: { search?: string; sort?: "recent" | "name" } = {}) => {
    const params = new URLSearchParams()
    if (opts.search) params.set("search", opts.search)
    if (opts.sort) params.set("sort", opts.sort)
    const query = params.toString()
    return apiFetch<ApiProject[]>(`/api/v1/orgs/${orgId}/projects${query ? `?${query}` : ""}`, {}, token)
  },

  get: (orgId: string, projectId: string, token: string) =>
    apiFetch<ApiProject>(`/api/v1/orgs/${orgId}/projects/${projectId}`, {}, token),

  /** sandboxed left out follows the organization's setting for new projects. */
  create: (orgId: string, name: string, slug: string, token: string, sandboxed?: boolean) =>
    apiFetch<ApiProject>(
      `/api/v1/orgs/${orgId}/projects`,
      { method: "POST", body: JSON.stringify({ name, slug, sandboxed }) },
      token
    ),

  update: (orgId: string, projectId: string, name: string, token: string) =>
    apiFetch<ApiProject>(
      `/api/v1/orgs/${orgId}/projects/${projectId}`,
      { method: "PATCH", body: JSON.stringify({ name }) },
      token
    ),

  sandbox: (orgId: string, projectId: string, token: string) =>
    apiFetch<ApiSandboxState>(`/api/v1/orgs/${orgId}/projects/${projectId}/sandbox`, {}, token),

  setSandbox: (orgId: string, projectId: string, on: boolean, token: string) =>
    apiFetch<ApiSandboxState>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/sandbox`,
      { method: "PUT", body: JSON.stringify({ on }) },
      token
    ),

  setNetworkOpen: (orgId: string, projectId: string, open: boolean, token: string) =>
    apiFetch<ApiProject>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/network-open`,
      { method: "PUT", body: JSON.stringify({ open }) },
      token
    ),

  delete: (orgId: string, projectId: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}`,
      { method: "DELETE" },
      token
    ),

  environments: (orgId: string, projectId: string, token: string) =>
    apiFetch<EnvironmentLevel[]>(`/api/v1/orgs/${orgId}/projects/${projectId}/environments`, {}, token),

  createEnvironment: (
    orgId: string,
    projectId: string,
    body: { name: string; relative_to: string; placement: "above" | "below" },
    token: string
  ) =>
    apiFetch<EnvironmentLevel>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/environments`,
      { method: "POST", body: JSON.stringify(body) },
      token
    ),

  board: (orgId: string, projectId: string, token: string) =>
    apiFetch<Board>(`/api/v1/orgs/${orgId}/projects/${projectId}/board`, {}, token),

  createGroup: (
    orgId: string,
    projectId: string,
    body: { name: string; service_ids: string[]; path: string[] },
    token: string
  ) =>
    apiFetch<{ id: string }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/promotion-groups`,
      { method: "POST", body: JSON.stringify(body) },
      token
    ),

  deleteGroup: (orgId: string, projectId: string, groupId: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/promotion-groups/${groupId}`,
      { method: "DELETE" },
      token
    ),

  renameEnvironment: (orgId: string, levelId: string, name: string, token: string) =>
    apiFetch<{ hostnames_changed: number }>(
      `/api/v1/orgs/${orgId}/projects/${levelId}/environment`,
      { method: "PATCH", body: JSON.stringify({ name }) },
      token
    ),

  /** Services in the project that are not staying up, and advice from their last builds, by service id. */
  /** Everything a level's map is drawn from, in one read. */
  map: (orgId: string, projectId: string, token: string) =>
    apiFetch<ApiProjectMap>(`/api/v1/orgs/${orgId}/projects/${projectId}/map`, {}, token),

  health: (orgId: string, projectId: string, token: string) =>
    apiFetch<{ services: Record<string, import("./services").ApiTrouble>; hints?: Record<string, import("./services").ApiHint[]> }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/health`,
      {},
      token
    ),

  /** Deletes a level and everything in it; groups skip it from then on. */
  deleteEnvironment: (orgId: string, levelId: string, token: string) =>
    apiFetch<{ services_removed: number; groups_shortened: string[]; groups_deleted: string[] }>(
      `/api/v1/orgs/${orgId}/projects/${levelId}/environment`,
      { method: "DELETE" },
      token
    ),

  renameGroup: (orgId: string, projectId: string, groupId: string, name: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/promotion-groups/${groupId}`,
      { method: "PATCH", body: JSON.stringify({ name }) },
      token
    ),

  addToGroup: (orgId: string, projectId: string, groupId: string, serviceIds: string[], token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/promotion-groups/${groupId}/services`,
      { method: "POST", body: JSON.stringify({ service_ids: serviceIds }) },
      token
    ),

  removeFromGroup: (orgId: string, projectId: string, groupId: string, lineageId: string, token: string) =>
    apiFetch<{ group_deleted: boolean }>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/promotion-groups/${groupId}/services/${lineageId}`,
      { method: "DELETE" },
      token
    ),

  /** Copy a service into a lower level as a group of its own. */
  copyToLevel: (orgId: string, serviceLevelId: string, serviceId: string, levelId: string, token: string) =>
    apiFetch<{ id: string }>(
      `/api/v1/orgs/${orgId}/projects/${serviceLevelId}/services/${serviceId}/copy-to-level`,
      { method: "POST", body: JSON.stringify({ level_id: levelId }) },
      token
    ),

  /** Delete a level's copy of a service; production's is untouched. */
  removeFromLevel: (orgId: string, levelId: string, serviceId: string, token: string) =>
    apiFetch<{ routes_removed: number; left_group: boolean; group_deleted: boolean }>(
      `/api/v1/orgs/${orgId}/projects/${levelId}/services/${serviceId}/level-copy`,
      { method: "DELETE" },
      token
    ),

  /** Run a service's current image in a lower level. */
  bringDown: (orgId: string, serviceLevelId: string, serviceId: string, levelId: string, token: string) =>
    apiFetch<{ id: string }>(
      `/api/v1/orgs/${orgId}/projects/${serviceLevelId}/services/${serviceId}/bring-down`,
      { method: "POST", body: JSON.stringify({ level_id: levelId }) },
      token
    ),

  /** Give a level its own copy of a database it uses from above. */
  ownDatabase: (
    orgId: string,
    levelId: string,
    body: { source_service_id: string; mode: "empty" | "clone" },
    token: string
  ) =>
    apiFetch<{ id: string }>(
      `/api/v1/orgs/${orgId}/projects/${levelId}/own-database`,
      { method: "POST", body: JSON.stringify(body) },
      token
    ),

  /** Promote a group's services from this level (projectId) to the next on its path. */
  promotePreflight: (orgId: string, levelId: string, groupId: string, token: string) =>
    apiFetch<PreflightNote[]>(
      `/api/v1/orgs/${orgId}/projects/${levelId}/promotion-groups/${groupId}/preflight`,
      {},
      token
    ),

  /** Overwrite also moves images older than the level above's, replacing what was built there. */
  promote: (orgId: string, levelId: string, groupId: string, token: string, overwrite = false) =>
    apiFetch<PromoteResult>(
      `/api/v1/orgs/${orgId}/projects/${levelId}/promotion-groups/${groupId}/promote${overwrite ? "?overwrite=true" : ""}`,
      { method: "POST" },
      token
    ),

  clearBuildCache: (orgId: string, projectId: string, token: string) =>
    apiFetch<void>(
      `/api/v1/orgs/${orgId}/projects/${projectId}/build-cache`,
      { method: "DELETE" },
      token
    ),
}

/** A level's map, in one read: what each tab reads for itself. */
export interface ApiProjectMap {
  services: import("./services").ApiService[]
  stacks: import("./stacks").ApiStack[]
  routes: import("./routes").ApiDbRoute[]
  volumes: import("./volumes").ApiVolume[]
  /** Why a service is not staying up, by service id. */
  troubles: Record<string, import("./services").ApiTrouble>
  hints: Record<string, import("./services").ApiHint[]>
  /** The services whose published variables each service reads, by service id. */
  reads: Record<string, string[]>
}
