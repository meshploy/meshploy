import { apiFetch } from "./core"
import type { ApiOrg } from "./orgs"

export type WorkspaceFeatureKey = "runners" | "previews"

/** A feature a workspace turns on, and what uses it: runner pools, or projects with previews on. */
export interface WorkspaceFeature {
  key: WorkspaceFeatureKey
  enabled: boolean
  used_by: { id: string; name: string }[]
}

export const features = {
  /** For owners and admins. Whether each is on is on the workspace itself, for everyone. */
  list: (orgId: string, token: string) =>
    apiFetch<WorkspaceFeature[]>(`/api/v1/orgs/${orgId}/features`, {}, token),

  /** Refused with 409 when turning off a feature something uses. */
  set: (orgId: string, key: WorkspaceFeatureKey, enabled: boolean, token: string) =>
    apiFetch<ApiOrg>(`/api/v1/orgs/${orgId}/features/${key}`, { method: "PUT", body: JSON.stringify({ enabled }) }, token),
}
