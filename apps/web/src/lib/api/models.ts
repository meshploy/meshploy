import { apiFetch } from "./core"

/** One file of a model. A size or checksum is empty until a download finds it out. */
export interface ApiModelFile {
  path: string
  /** Its host alone for whoever may not change the model. */
  url?: string
  /** Loading it can run code that was put in it. */
  runs_code?: boolean
  size_bytes: number
  sha256: string
  /** How the checksum is known: the source lists it, someone typed it, or the first download set it. */
  checked_against: "" | "publisher" | "given" | "first_download"
}

/** A model's files on one machine, for one project or level. */
export interface ApiModelCopy {
  id: string
  node_id: string
  node_name: string
  level_id: string
  level_name: string
  status: "downloading" | "ready" | "failed"
  outdated: boolean
  bytes_done: number
  bytes_total: number
  message: string
  last_used_at: string
}

export interface ApiModel {
  id: string
  name: string
  source: "huggingface" | "url"
  repo: string
  revision: string
  license: string
  credential_id: string | null
  storage_gb: number
  size_bytes: number
  stack_id: string | null
  project_id: string
  level_name: string
  inherited: boolean
  files: ApiModelFile[]
  copies: ApiModelCopy[]
  services: { service_id: string; service_name: string; level_id: string; level_name: string; mount_path: string }[]
  /** How many more services use it, in levels the caller may not see. */
  services_elsewhere?: number
  /** The apps it runs as. */
  apis?: ApiModelApi[]
  created_at: string
  updated_at: string
}

/** An app a model runs as, answering as OpenAI's API does. */
export interface ApiModelApi {
  service_id: string
  name: string
  level_id: string
  status: string
  url: string
  model: string
  variable_group_id: string | null
  variable_group: string
}

/** Who has the key of a model that runs as an API. */
export interface ApiModelCaller {
  kind: "service" | "job"
  name: string
  level: string
  /** Whether a change of the key starts it again by itself. */
  restarted: boolean
}

export interface ApiModelAnswer { text: string; tokens: number; per_second: number; cut: boolean }

/** A Hugging Face repository's files at one commit. */
export interface ApiModelRevision {
  repo: string
  revision: string
  license: string
  gated: boolean
  files: { path: string; size: number; sha256?: string; runs_code?: boolean }[]
}

export interface ModelBody {
  name: string
  source: "huggingface" | "url"
  repo?: string
  revision?: string
  files: { path: string; url?: string; sha256?: string }[]
  storage_gb?: number
  credential_id?: string
}

/** A saved Hugging Face token, without the token. */
export interface ApiModelToken {
  id: string
  name: string
  account: string
  every_project: boolean
  created_at: string
}

export interface ApiServiceModels {
  models: { model_id: string; name: string; source: string; repo: string; revision: string; size_bytes: number; mount_path: string }[]
  /** What the last successful deploy started the service with. */
  deployed: { name: string; source: string; repo?: string; revision?: string; path: string }[]
}

/** The app a model runs as, and how other apps call it. */
export interface ApiRunningModel {
  service_id: string
  name: string
  deployment_id: string
  url: string
  model: string
  variable_group_id: string
  variable_group: string
}

const base = (orgId: string, projectId: string) => `/api/v1/orgs/${orgId}/projects/${projectId}`

export const models = {
  list: (orgId: string, projectId: string, token: string) =>
    apiFetch<{ models: ApiModel[] }>(`${base(orgId, projectId)}/models`, {}, token),
  get: (orgId: string, projectId: string, id: string, token: string) =>
    apiFetch<ApiModel>(`${base(orgId, projectId)}/models/${id}`, {}, token),
  lookup: (orgId: string, projectId: string, body: { repo: string; revision?: string; credential_id?: string }, token: string) =>
    apiFetch<ApiModelRevision>(`${base(orgId, projectId)}/models/lookup`, { method: "POST", body: JSON.stringify(body) }, token),
  create: (orgId: string, projectId: string, body: ModelBody, token: string) =>
    apiFetch<ApiModel>(`${base(orgId, projectId)}/models`, { method: "POST", body: JSON.stringify(body) }, token),
  update: (orgId: string, projectId: string, id: string, body: ModelBody, token: string) =>
    apiFetch<ApiModel>(`${base(orgId, projectId)}/models/${id}`, { method: "PATCH", body: JSON.stringify(body) }, token),
  delete: (orgId: string, projectId: string, id: string, token: string) =>
    apiFetch<{ message: string }>(`${base(orgId, projectId)}/models/${id}`, { method: "DELETE" }, token),
  download: (orgId: string, projectId: string, id: string, nodeId: string, token: string) =>
    apiFetch<ApiModelCopy>(`${base(orgId, projectId)}/models/${id}/download`, { method: "POST", body: JSON.stringify(nodeId ? { node_id: nodeId } : {}) }, token),
  run: (orgId: string, projectId: string, id: string, body: { name?: string; file?: string }, token: string) =>
    apiFetch<ApiRunningModel>(`${base(orgId, projectId)}/models/${id}/run`, { method: "POST", body: JSON.stringify(body) }, token),
  runCheck: (orgId: string, projectId: string, id: string, file: string, token: string) =>
    apiFetch<{ memory_request: string; memory_limit: string; notes: { kind: string; message: string }[] }>(`${base(orgId, projectId)}/models/${id}/run?file=${encodeURIComponent(file)}`, {}, token),
  ask: (orgId: string, projectId: string, serviceId: string, message: string, token: string) =>
    apiFetch<ApiModelAnswer>(`${base(orgId, projectId)}/services/${serviceId}/ask-model`, { method: "POST", body: JSON.stringify({ message }) }, token),
  callers: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<{ callers: ApiModelCaller[] }>(`${base(orgId, projectId)}/services/${serviceId}/model-key/callers`, {}, token),
  changeKey: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<{ deployment_id: string; callers: ApiModelCaller[] }>(`${base(orgId, projectId)}/services/${serviceId}/model-key`, { method: "POST" }, token),
  check: (orgId: string, projectId: string, id: string, token: string) =>
    apiFetch<{ copies: number }>(`${base(orgId, projectId)}/models/${id}/check`, { method: "POST" }, token),
  forService: (orgId: string, projectId: string, serviceId: string, token: string) =>
    apiFetch<ApiServiceModels>(`${base(orgId, projectId)}/services/${serviceId}/models`, {}, token),
  attach: (orgId: string, projectId: string, serviceId: string, id: string, mountPath: string, token: string) =>
    apiFetch<{ mount_path: string }>(`${base(orgId, projectId)}/services/${serviceId}/models/${id}`, { method: "PUT", body: JSON.stringify(mountPath ? { mount_path: mountPath } : {}) }, token),
  detach: (orgId: string, projectId: string, serviceId: string, id: string, token: string) =>
    apiFetch<{ message: string }>(`${base(orgId, projectId)}/services/${serviceId}/models/${id}`, { method: "DELETE" }, token),
}

export const modelTokens = {
  list: (orgId: string, projectId: string, token: string) =>
    apiFetch<{ tokens: ApiModelToken[] }>(`${base(orgId, projectId)}/model-tokens`, {}, token),
  add: (orgId: string, projectId: string, body: { name: string; token: string; every_project?: boolean }, token: string) =>
    apiFetch<ApiModelToken>(`${base(orgId, projectId)}/model-tokens`, { method: "POST", body: JSON.stringify(body) }, token),
  replace: (orgId: string, projectId: string, id: string, secret: string, token: string) =>
    apiFetch<ApiModelToken>(`${base(orgId, projectId)}/model-tokens/${id}`, { method: "PUT", body: JSON.stringify({ token: secret }) }, token),
  delete: (orgId: string, projectId: string, id: string, token: string) =>
    apiFetch<{ message: string }>(`${base(orgId, projectId)}/model-tokens/${id}`, { method: "DELETE" }, token),
}
