import { apiFetch } from "./core"

/** How a project previews its pull requests. */
export interface PreviewSettings {
  base_level_id: string
  max_active: number
  idle_days: number
  use_production_database: boolean
  /** No comment is kept on the pull requests. */
  comments_off: boolean
  /** The connection that was not allowed to comment, a GitHub App by its slug; absent when none was refused. */
  comments_refused?: string
  /** That connection's provider. */
  comments_refused_by?: string
  /** Why the last look at the pull requests failed; absent when it did not. */
  last_error?: string
  /** When the pull requests were last looked at; absent until they are, with the settings as they are. */
  checked_at?: string
}

export interface PreviewState {
  enabled: boolean
  settings?: PreviewSettings
  /** The repositories previews are made of: those a service here is built from whose pull requests can be read. */
  repos: string[]
  /** Services in production, databases aside, that previews call. */
  production_services: string[]
}

export type PreviewStatus = "live" | "waiting" | "idle" | "removed" | "failed"

/** An open pull request, and the level that runs it. */
export interface Preview {
  id: string
  repo: string
  number: number
  title: string
  url: string
  branch: string
  status: PreviewStatus
  error?: string
  commit: string
  deployed_commit: string
  /** The project row it runs in, while it has one. */
  level_id?: string
  level_name?: string
  last_activity_at: string
  services: { id: string; name: string; type: "application" | "database"; status: string }[]
  hostnames: string[]
}

export type PreviewSettingsInput = Pick<PreviewSettings, "base_level_id" | "max_active" | "idle_days" | "use_production_database" | "comments_off">

const at = (orgId: string, projectId: string) => `/api/v1/orgs/${orgId}/projects/${projectId}`

export const previews = {
  settings: (orgId: string, projectId: string, token: string) =>
    apiFetch<PreviewState>(`${at(orgId, projectId)}/preview-settings`, {}, token),

  /** Turns previews on, or changes how they are made. */
  save: (orgId: string, projectId: string, body: PreviewSettingsInput, token: string) =>
    apiFetch<PreviewState>(`${at(orgId, projectId)}/preview-settings`, { method: "PUT", body: JSON.stringify(body) }, token),

  /** Turns previews off and deletes the ones there are. */
  disable: (orgId: string, projectId: string, token: string) =>
    apiFetch<void>(`${at(orgId, projectId)}/preview-settings`, { method: "DELETE" }, token),

  list: (orgId: string, projectId: string, token: string) =>
    apiFetch<Preview[]>(`${at(orgId, projectId)}/previews`, {}, token),

  /** Looks at the open pull requests now, in the background. */
  sync: (orgId: string, projectId: string, token: string) =>
    apiFetch<void>(`${at(orgId, projectId)}/previews/sync`, { method: "POST" }, token),

  /** Deletes a preview until its pull request's next push. */
  remove: (orgId: string, projectId: string, previewId: string, token: string) =>
    apiFetch<void>(`${at(orgId, projectId)}/previews/${previewId}`, { method: "DELETE" }, token),
}
