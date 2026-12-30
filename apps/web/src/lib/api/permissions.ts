import { apiFetch } from "./core"

/** "production" is that level alone, named by the project's id; "project" covers every level. */
export type ResourceType = "project" | "production" | "service" | "stack" | "job" | "route"
export type ResourceAction = "view" | "create" | "deploy" | "update" | "delete"

export const RESOURCE_ACTIONS: ResourceAction[] = ["view", "create", "deploy", "update", "delete"]

/** Where a grant comes from when it is not given directly: another source an edition manages. */
export interface GrantVia {
  kind: string
  id: string
  /** The kind of source, as a person reads it. */
  label: string
  name: string
  /** The console path where the source is managed. */
  link?: string
}

/** The source's kind and name ("<label> <name>"), for a tooltip or a note. */
export function viaText(v: GrantVia) {
  return `${v.label} ${v.name || "(removed)"}`.trim()
}

export interface ApiPermission {
  id: string
  resource_type: ResourceType
  resource_id: string
  action: ResourceAction
  resource_name?: string
  parent_project_id?: string
  /** Set when the grant comes from another source; it is changed there, not here. */
  via?: GrantVia
}

export interface PermissionBody {
  resource_type: ResourceType
  resource_id: string
  action: ResourceAction
}

export interface PermissionsWithUserDTO {
  user_id: string
  user_name: string
  user_email: string
  action: ResourceAction
  via?: GrantVia
}

/** Who may do one kind of action with a lasting impact, as the server applies it. */
export interface GridRule {
  label: string
  /** The actions it covers. */
  holds: string[]
  needs: "update" | "delete" | "admin" | "owner" | "server_owner"
  /** Whether an agent, or an application through OAuth, may, where nothing is to confirm. */
  agent: boolean
  app: boolean
  /** When a person confirms it's them: no agent and no application does it then. */
  confirm: "never" | "in_production" | "always"
}

export const permissions = {
  grid: (token: string) => apiFetch<GridRule[]>("/api/v1/access-grid", {}, token),

  listForMember: (orgId: string, userId: string, token: string) =>
    apiFetch<ApiPermission[]>(`/api/v1/orgs/${orgId}/members/${userId}/permissions`, {}, token),

  listForResource: (orgId: string, resourceType: Exclude<ResourceType, "route">, resourceId: string, token: string) =>
    apiFetch<PermissionsWithUserDTO[]>(`/api/v1/orgs/${orgId}/${resourceType}s/${resourceId}/permissions`, {}, token),

  grant: (orgId: string, userId: string, body: PermissionBody, token: string) =>
    apiFetch<void>(`/api/v1/orgs/${orgId}/members/${userId}/permissions`, {
      method: "POST",
      body: JSON.stringify(body),
    }, token),

  revoke: (orgId: string, userId: string, body: PermissionBody, token: string) =>
    apiFetch<void>(`/api/v1/orgs/${orgId}/members/${userId}/permissions`, {
      method: "DELETE",
      body: JSON.stringify(body),
    }, token),
}
