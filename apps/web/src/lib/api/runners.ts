import { apiFetch } from "./core"
import { gitIntegrations } from "./git-integrations"

/** A GitHub App that only runs CI jobs on the workspace's machines. */
export interface RunnersApp {
  id: string
  name: string
  gh_app_slug?: string
  connected: boolean
  created_at: string
}

/** A pool of ephemeral GitHub Actions runners, with what is happening in it now. */
export interface RunnerPool {
  id: string
  name: string
  git_integration_id: string
  owner: string
  repo: string
  scale_set_id: number
  max_concurrent: number
  /** What each runner reserves: small, standard or large. */
  size: RunnerSizeName
  /** The machines its runners may run on; empty is every machine that builds. */
  nodes: string[]
  image: string
  sandboxed: boolean
  enabled: boolean
  last_error: string
  last_error_at?: string
  created_at: string
  /** Whether its listener holds GitHub's session now. */
  listening: boolean
  /** GitHub's counts at the last message: jobs given to the pool (waiting or running), and those running. */
  assigned: number
  running: number
  /** Runner Jobs in the cluster that have not finished. */
  runners: number
  /** How many of its runner pods each machine holds now. */
  placement: Record<string, number>
  /** How many of its runners each machine it may use could run at once, and their sum. */
  fits: Record<string, number>
  capacity: number
}

export type RunnerSizeName = "small" | "standard" | "large"

/** What each size reserves on its machine; a runner may use twice the CPU when the machine is idle. */
export const RUNNER_SIZES: { value: RunnerSizeName; label: string; detail: string }[] = [
  { value: "small", label: "Small", detail: "1 CPU, 2 GB" },
  { value: "standard", label: "Standard", detail: "2 CPU, 4 GB" },
  { value: "large", label: "Large", detail: "4 CPU, 8 GB" },
]

/** One CI job a pool was given, filled in as it is assigned, starts and finishes. */
export interface RunnerJob {
  id: string
  pool_id: string
  job_id: string
  /** For an open job GitHub has not said started: what its runner is doing now. */
  runner_state?: "starting" | "running"
  runner_request_id: number
  owner: string
  repo: string
  workflow_ref: string
  job_name: string
  workflow_run_id: number
  event: string
  runner_name: string
  node_name: string
  /** GitHub's result; empty while the job is open. */
  result: string
  queued_at?: string
  started_at?: string
  finished_at?: string
  created_at: string
}

export interface RunnerJobQuery {
  state?: "open" | "done"
  limit?: number
  /** The previous page's next, to read the page after it. */
  before?: string
  /** Only jobs finished after this time. */
  after?: string
  repo?: string
  result?: string
  node?: string
}

export interface RunnerJobPage {
  jobs: RunnerJob[]
  /** Empty on the last page. */
  next?: string
}

/** A pool's last 24 hours, counted on the server, and what its history may be filtered by. */
export interface RunnerPoolSummary {
  jobs: number
  failed: number
  median_wait?: number
  median_run?: number
  run_minutes: number
  by_node: Record<string, number>
  repos: string[]
  results: string[]
  nodes: string[]
}

export interface NewRunnerPool {
  name: string
  git_integration_id: string
  repo?: string
  max_concurrent?: number
  nodes?: string[]
  sandboxed?: boolean
  size?: RunnerSizeName
}

export interface RunnerPoolChange {
  size?: RunnerSizeName
  max_concurrent?: number
  nodes?: string[]
  sandboxed?: boolean
  enabled?: boolean
}

export const runners = {
  apps: (orgId: string, token: string) =>
    apiFetch<RunnersApp[]>(`/api/v1/orgs/${orgId}/runners/github-apps`, {}, token),

  createApp: (orgId: string, githubOrg: string, token: string) =>
    apiFetch<{ integration: RunnersApp; github_url: string; manifest: string }>(
      `/api/v1/orgs/${orgId}/runners/github-app`,
      { method: "POST", body: JSON.stringify({ github_org: githubOrg || undefined }) },
      token,
    ),

  pools: (orgId: string, token: string) =>
    apiFetch<RunnerPool[]>(`/api/v1/orgs/${orgId}/runner-pools`, {}, token),

  pool: (orgId: string, poolId: string, token: string) =>
    apiFetch<RunnerPool>(`/api/v1/orgs/${orgId}/runner-pools/${poolId}`, {}, token),

  createPool: (orgId: string, body: NewRunnerPool, token: string) =>
    apiFetch<RunnerPool>(`/api/v1/orgs/${orgId}/runner-pools`, { method: "POST", body: JSON.stringify(body) }, token),

  updatePool: (orgId: string, poolId: string, body: RunnerPoolChange, token: string) =>
    apiFetch<RunnerPool>(`/api/v1/orgs/${orgId}/runner-pools/${poolId}`, { method: "PATCH", body: JSON.stringify(body) }, token),

  deletePool: (orgId: string, poolId: string, token: string) =>
    apiFetch<void>(`/api/v1/orgs/${orgId}/runner-pools/${poolId}`, { method: "DELETE" }, token),

  /** Jobs open now (oldest first), or finished ones a page at a time, newest first. */
  jobs: (orgId: string, poolId: string, token: string, q: RunnerJobQuery = {}) => {
    const params = new URLSearchParams()
    for (const [k, v] of Object.entries(q)) if (v !== undefined && v !== "") params.set(k, String(v))
    return apiFetch<RunnerJobPage>(`/api/v1/orgs/${orgId}/runner-pools/${poolId}/jobs?${params}`, {}, token)
  },

  summary: (orgId: string, poolId: string, token: string) =>
    apiFetch<RunnerPoolSummary>(`/api/v1/orgs/${orgId}/runner-pools/${poolId}/summary`, {}, token),

  startRunner: (orgId: string, poolId: string, token: string) =>
    apiFetch<{ name: string }>(`/api/v1/orgs/${orgId}/runner-pools/${poolId}/runners`, { method: "POST" }, token),
}

/** The snippet a workflow uses to run on a pool. */
export function runsOnSnippet(pool: Pick<RunnerPool, "name">) {
  return `jobs:\n  test:\n    runs-on: ${pool.name}`
}

/** Seconds between two times, or undefined when either is missing. */
export function secondsBetween(from?: string, to?: string) {
  if (!from || !to) return undefined
  return Math.max(0, (new Date(to).getTime() - new Date(from).getTime()) / 1000)
}

/** A duration as "2m 41s", "38s" or "1h 4m". */
export function formatDuration(seconds?: number) {
  if (seconds === undefined) return ""
  const s = Math.round(seconds)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

/** What a pool is doing, in one short phrase, and whether it needs a look. */
export function poolState(p: RunnerPool): { text: string; warn: boolean } {
  const waiting = Math.max(0, p.assigned - p.running)
  if (!p.enabled) return { text: "Paused", warn: false }
  if (p.last_error) return { text: "Runners cannot start", warn: true }
  if (!p.listening) return { text: "Connecting to GitHub", warn: false }
  if (waiting > 0 && p.runners >= p.max_concurrent) return { text: "At capacity", warn: true }
  if (p.running > 0) return { text: "Running jobs", warn: false }
  return { text: "Waiting for jobs", warn: false }
}

/** Where a pool's runners may go, in words. */
export function allowedMachines(p: Pick<RunnerPool, "nodes">, label = (node: string) => node) {
  return p.nodes.length ? p.nodes.map(label).join(", ") : "Every machine that builds"
}

/** Where its runners are now, as "2 on gateway · 1 on worker-1", or "". */
export function placementText(p: Pick<RunnerPool, "placement">, label = (node: string) => node) {
  return Object.entries(p.placement ?? {}).sort((a, b) => b[1] - a[1]).map(([n, c]) => `${c} on ${label(n)}`).join(" · ")
}

/** The size's label and what it reserves, as "Standard, 2 CPU, 4 GB". */
export function sizeText(size: RunnerSizeName) {
  const s = RUNNER_SIZES.find(x => x.value === size) ?? RUNNER_SIZES[1]
  return `${s.label}, ${s.detail}`
}

/** Opens GitHub's page that makes a runners App in githubOrg, filled in. */
export async function startCreateApp(orgId: string, githubOrg: string, token: string) {
  const { github_url, manifest } = await runners.createApp(orgId, githubOrg.trim(), token)
  const form = document.createElement("form")
  form.method = "POST"; form.action = github_url
  const input = document.createElement("input")
  input.type = "hidden"; input.name = "manifest"; input.value = manifest
  form.appendChild(input); document.body.appendChild(form); form.submit()
}

/** Opens GitHub's page that installs a runners App on its organisation. */
export async function startInstall(orgId: string, app: RunnersApp, token: string) {
  const { url } = await gitIntegrations.installUrl(orgId, app.id, token)
  window.location.href = url
}
