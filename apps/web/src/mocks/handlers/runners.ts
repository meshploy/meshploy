import { http, HttpResponse } from "msw"
import type { RunnerJob, RunnerPool, RunnersApp } from "@/lib/api/runners"

// The demo's CI runners: one installed runners App, a busy pool and one whose
// runner cannot start, with a day of jobs.

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()

const app: RunnersApp = { id: "runners-app-1", name: "acme-org", gh_app_slug: "acme-meshploy-runners", connected: true, created_at: ago(60 * 24 * 3) }

// A second organisation connected, and a third whose App waits to be installed.
const apps: RunnersApp[] = [app,
  { ...app, id: "runners-app-2", name: "acme-labs", gh_app_slug: "acme-labs-meshploy-runners" },
  { ...app, id: "runners-app-3", name: "acme-x", gh_app_slug: "acme-x-meshploy-runners", connected: false }]

const pools: RunnerPool[] = [
  {
    id: "pool-ci", name: "ci", git_integration_id: app.id, owner: "acme-org", repo: "", scale_set_id: 77,
    max_concurrent: 4, size: "standard", nodes: [], image: "", sandboxed: false, enabled: true, last_error: "",
    created_at: ago(60 * 24 * 3), listening: true, assigned: 3, running: 2, runners: 3,
    placement: { gateway: 1, "worker-1": 2 }, fits: { gateway: 2 }, capacity: 2,
  },
  {
    id: "pool-heavy", name: "heavy", git_integration_id: app.id, owner: "acme-org", repo: "", scale_set_id: 78,
    max_concurrent: 2, size: "large", nodes: ["worker-1"], image: "ghcr.io/acme/runner-big:2.338.2", sandboxed: false, enabled: true,
    last_error: "a runner failed to start, so new ones wait 2m0s: ErrImagePull: pull access denied for ghcr.io/acme/runner-big",
    last_error_at: ago(1), created_at: ago(60 * 24), listening: true, assigned: 1, running: 0, runners: 0, placement: {}, fits: { "worker-1": 1 }, capacity: 1,
  },
]

const repos = ["acme-org/api", "acme-org/web", "acme-org/worker"]
const names = ["test", "lint", "typecheck", "e2e", "build"]
const events = ["push", "pull_request", "push", "push", "workflow_dispatch"]
const nodes = ["gateway", "worker-1", "worker-1", "gateway"]
const results = ["succeeded", "succeeded", "succeeded", "failed", "succeeded", "succeeded", "canceled", "succeeded"]

function history(pool: string, count: number): RunnerJob[] {
  const out: RunnerJob[] = []
  for (let i = 0; i < count; i++) {
    const [owner, repo] = repos[i % repos.length].split("/")
    const queued = 3 + i * 23
    const wait = 4 + (i * 7) % 11
    const run = 40 + (i * 53) % 420
    const open = pool === "pool-ci" && i < 3
    out.push({
      id: `${pool}-job-${i}`, pool_id: pool, job_id: `${pool}-${9400 - i}`, runner_request_id: 1000 + i, owner, repo,
      workflow_ref: `${owner}/${repo}/.github/workflows/ci.yml@refs/heads/main`, job_name: names[i % names.length],
      workflow_run_id: 9400 - i, event: events[i % events.length],
      runner_name: i === 2 && open ? "" : `${pool === "pool-ci" ? "ci" : "heavy"}-${(0x3a91c2 + i * 7919).toString(16).slice(0, 8)}`,
      node_name: i === 2 && open ? "" : nodes[i % nodes.length],
      result: open ? "" : results[i % results.length],
      queued_at: ago(queued),
      started_at: i === 2 && open ? undefined : ago(queued - wait / 60),
      finished_at: open ? undefined : ago(Math.max(0, queued - wait / 60 - run / 60)),
      created_at: ago(queued),
    })
  }
  return out
}

const jobs: Record<string, RunnerJob[]> = { "pool-ci": history("pool-ci", 143), "pool-heavy": history("pool-heavy", 4) }

const secs = (a?: string, b?: string) => a && b ? (new Date(b).getTime() - new Date(a).getTime()) / 1000 : undefined
const medianOf = (v: number[]) => v.length ? [...v].sort((a, b) => a - b)[Math.floor(v.length / 2)] : undefined

/** The pools there are now, for Features. */
export const demoPools = () => pools.map((p) => ({ id: p.id, name: p.name }))

export const runnersHandlers = [
  // Removing a runners App, as the API does: refused while pools use it.
  http.delete("/api/v1/orgs/:orgId/git-integrations/:id", ({ params }) => {
    const i = apps.findIndex(a => a.id === params.id)
    if (i < 0) return undefined
    const used = pools.filter(p => p.git_integration_id === params.id).length
    if (used) return HttpResponse.json({ detail: `${used} runner pools use this GitHub App: remove them first` }, { status: 409 })
    apps.splice(i, 1)
    return new HttpResponse(null, { status: 204 })
  }),
  // ?setup shows the page before the App exists, ?setup=install after it is
  // made and before it is installed.
  http.get("/api/v1/orgs/:orgId/runners/github-apps", () => {
    const setup = new URLSearchParams(window.location.search).get("setup")
    if (setup === "install") return HttpResponse.json([{ ...app, connected: false }])
    if (setup !== null && setup !== "pools") return HttpResponse.json([])
    return HttpResponse.json(apps)
  }),
  http.post("/api/v1/orgs/:orgId/runners/github-app", () =>
    HttpResponse.json({ detail: "The demo does not create GitHub Apps" }, { status: 501 })),
  // ?setup=pools shows the page once the App is installed and before any pool.
  http.get("/api/v1/orgs/:orgId/runner-pools", () =>
    HttpResponse.json(new URLSearchParams(window.location.search).get("setup") === "pools" ? [] : pools)),
  http.get("/api/v1/orgs/:orgId/runner-pools/:poolId", ({ params }) => {
    const pool = pools.find(p => p.id === params.poolId)
    return pool ? HttpResponse.json(pool) : HttpResponse.json({ detail: "runner pool not found" }, { status: 404 })
  }),
  http.post("/api/v1/orgs/:orgId/runner-pools", async ({ request }) => {
    const body = await request.json() as { name: string; max_concurrent?: number; repo?: string; nodes?: string[]; sandboxed?: boolean; size?: RunnerPool["size"] }
    if (pools.some(p => p.name === body.name)) return HttpResponse.json({ detail: "this workspace already has a pool with that name" }, { status: 409 })
    const pool: RunnerPool = {
      id: `pool-${body.name}`, name: body.name, git_integration_id: app.id, owner: app.name, repo: body.repo ?? "", scale_set_id: 0,
      max_concurrent: body.max_concurrent || 2, size: body.size ?? "standard", nodes: body.nodes ?? [], image: "", sandboxed: !!body.sandboxed, enabled: true,
      last_error: "", created_at: new Date().toISOString(), listening: false, assigned: 0, running: 0, runners: 0, placement: {}, fits: { gateway: 2 }, capacity: 2,
    }
    pools.push(pool)
    jobs[pool.id] = []
    return HttpResponse.json(pool, { status: 201 })
  }),
  http.patch("/api/v1/orgs/:orgId/runner-pools/:poolId", async ({ params, request }) => {
    const pool = pools.find(p => p.id === params.poolId)
    if (!pool) return HttpResponse.json({ detail: "runner pool not found" }, { status: 404 })
    Object.assign(pool, await request.json())
    return HttpResponse.json(pool)
  }),
  http.delete("/api/v1/orgs/:orgId/runner-pools/:poolId", ({ params }) => {
    const i = pools.findIndex(p => p.id === params.poolId)
    if (i >= 0) pools.splice(i, 1)
    return new HttpResponse(null, { status: 204 })
  }),
  // Paged as the API is: open jobs oldest first, finished ones newest first
  // by when they finished, 50 a page, filtered, or only those finished after a time.
  http.get("/api/v1/orgs/:orgId/runner-pools/:poolId/jobs", ({ params, request }) => {
    const q = new URL(request.url).searchParams
    const all = jobs[params.poolId as string] ?? []
    if (q.get("state") === "open") return HttpResponse.json({ jobs: all.filter(j => !j.result).reverse() })
    let done = all.filter(j => j.result && j.finished_at).sort((a, b) => b.finished_at!.localeCompare(a.finished_at!))
    const repo = q.get("repo"), result = q.get("result"), node = q.get("node"), after = q.get("after")
    if (repo) done = done.filter(j => `${j.owner}/${j.repo}` === repo)
    if (result) done = done.filter(j => j.result === result)
    if (node) done = done.filter(j => j.node_name === node)
    if (after) done = done.filter(j => j.finished_at! > after)
    const start = Number(q.get("before") ?? 0)
    const limit = Number(q.get("limit") ?? 50)
    const page = done.slice(start, start + limit)
    return HttpResponse.json({ jobs: page, next: start + limit < done.length ? String(start + limit) : undefined })
  }),
  http.get("/api/v1/orgs/:orgId/runner-pools/:poolId/summary", ({ params }) => {
    const all = (jobs[params.poolId as string] ?? []).filter(j => j.result)
    const day = all.filter(j => j.finished_at && Date.now() - new Date(j.finished_at).getTime() < 86_400_000)
    const runs = day.map(j => secs(j.started_at, j.finished_at)).filter((x): x is number => x !== undefined)
    const by_node: Record<string, number> = {}
    for (const j of day) if (j.node_name) by_node[j.node_name] = (by_node[j.node_name] ?? 0) + 1
    return HttpResponse.json({
      jobs: day.length, failed: day.filter(j => j.result === "failed").length,
      median_wait: medianOf(day.map(j => secs(j.queued_at, j.started_at)).filter((x): x is number => x !== undefined)),
      median_run: medianOf(runs), run_minutes: Math.round(runs.reduce((a, b) => a + b, 0) / 60), by_node,
      repos: [...new Set(all.map(j => `${j.owner}/${j.repo}`))].sort(),
      results: [...new Set(all.map(j => j.result))].sort(),
      nodes: [...new Set(all.map(j => j.node_name).filter(Boolean))].sort(),
    })
  }),
  http.post("/api/v1/orgs/:orgId/runner-pools/:poolId/runners", ({ params }) => {
    const pool = pools.find(p => p.id === params.poolId)
    if (pool) pool.runners++
    return HttpResponse.json({ name: `${pool?.name ?? "ci"}-${Math.random().toString(16).slice(2, 10)}` }, { status: 201 })
  }),
]
