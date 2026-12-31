import { http, HttpResponse } from "msw"
import { demoServiceApi } from "../data"
import { canRunCode } from "@/components/models/model-draft"
import { modelCategories } from "@/components/models/model-picks"
import { db, record, now, type DemoRecord } from "../state"

const P = "/api/v1/orgs/:orgId/projects/:projectId"
const json = (body: unknown, status = 200) => HttpResponse.json(body as never, { status })
const fail = (detail: string, status = 400) => json({ status, title: "Error", detail }, status)

// What Hugging Face would list, for the repositories the demo knows.
const repos: Record<string, { license: string; gated?: boolean; files: { path: string; size: number; sha256?: string }[] }> = {
  "fal/AuraFace-v1": {
    license: "apache-2.0",
    files: [
      { path: "README.md", size: 2310 },
      { path: "genderage.onnx", size: 1322532, sha256: "4fde69b1c810857b88c64a335084f1c3fe8f01246c9a191b48c7bb756d6652fb" },
      { path: "glintr100.onnx", size: 260694151, sha256: "a7933ea5330113b01c9b60351d8f4c33003f145d8470ac5f0e52ee2effe25c60" },
    ],
  },
  "opencv/face_detection_yunet": {
    license: "mit",
    files: [{ path: "README.md", size: 3120 }, { path: "face_detection_yunet_2023mar.onnx", size: 232589, sha256: "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4" }],
  },
  "example/old-detector": { license: "agpl-3.0", files: [{ path: "detector.pt", size: 6549796, sha256: "7".repeat(64) }, { path: "detector.onnx", size: 12851047, sha256: "8".repeat(64) }] },
  "example/gated-model": { license: "other", gated: true, files: [{ path: "weights.safetensors", size: 734003200, sha256: "5".repeat(64) }] },
}
for (const p of modelCategories.flatMap((c) => c.picks)) {
  repos[p.repo] ??= { license: "apache-2.0", files: [{ path: "README.md", size: 2048 }, ...p.files.map(([path, size]) => ({ path, size, ...(size > 10_000_000 ? { sha256: "c".repeat(64) } : {}) }))] }
}
const commit = "af6d057c9b0ec4071d4c49c80e3539258798b609"

/** A download the demo is running moves on a little each time it is looked at. */
function advance(m: DemoRecord) {
  for (const c of m.copies) {
    if (c.status !== "downloading") continue
    c.bytes_done = Math.min(c.bytes_total, c.bytes_done + Math.ceil(c.bytes_total / 4))
    if (c.bytes_done === c.bytes_total) c.status = "ready"
  }
  return {
    level_name: "production", inherited: false, ...m,
    apis: (m.apis ?? []).flatMap((a: DemoRecord) => { const s = db.services.find((x) => x.id === a.service_id); return s ? [{ ...a, status: s.status }] : [] }),
    files: m.files.map((f: DemoRecord) => ({ ...f, runs_code: canRunCode(f.path) })),
    size_bytes: m.files.reduce((n: number, f: DemoRecord) => n + f.size_bytes, 0) }
}
const find = (id: unknown) => db.models.find((m) => m.id === id)

function made(b: any) {
  const known = b.source === "huggingface" ? repos[b.repo] : undefined
  return {
    name: b.name, source: b.source, repo: b.repo ?? "", revision: b.source === "huggingface" ? commit : "", credential_id: b.credential_id ?? null, license: known?.license ?? "", storage_gb: b.storage_gb ?? 1,
    files: b.files.map((f: any) => {
      const listed = known?.files.find((k) => k.path === f.path)
      return { path: f.path, url: f.url, size_bytes: listed?.size ?? 0, sha256: listed?.sha256 ?? f.sha256 ?? "", checked_against: listed?.sha256 ? "publisher" : f.sha256 ? "given" : "" }
    }),
  }
}

const callers = [{ kind: "service", name: "web", level: "production", restarted: true }, { kind: "service", name: "web", level: "staging", restarted: false }]

let tokens: { id: string; name: string; account: string; every_project: boolean; created_at: string }[] = []

export const modelHandlers = [
  http.get(`${P}/model-tokens`, () => json({ tokens })),
  http.post(`${P}/model-tokens`, async ({ request }) => {
    const b = (await request.json()) as { name: string; token: string; every_project?: boolean }
    if (!b.token.startsWith("hf_")) return fail("Hugging Face does not accept this token")
    if (tokens.some((t) => t.name === b.name)) return fail(`there is already a token named ${b.name}`, 409)
    const t = { id: crypto.randomUUID(), name: b.name, account: "demo", every_project: !!b.every_project, created_at: now() }
    tokens.push(t)
    return json(t, 201)
  }),
  http.put(`${P}/model-tokens/:id`, async ({ params, request }) => {
    const b = (await request.json()) as { token: string }
    return b.token.startsWith("hf_") ? json(tokens.find((t) => t.id === params.id)) : fail("Hugging Face does not accept this token")
  }),
  http.delete(`${P}/model-tokens/:id`, ({ params }) => {
    const using = db.models.filter((m) => m.credential_id === params.id).map((m) => m.name)
    if (using.length) return fail(`the token is still used by ${using.join(", ")}: replace it, or change them first`, 409)
    tokens = tokens.filter((t) => t.id !== params.id)
    return json({ message: "token deleted" })
  }),
  http.get(`${P}/models`, ({ params }) => json({ models: db.models.filter((m) => m.project_id === params.projectId).map(advance) })),
  http.post(`${P}/models/lookup`, async ({ request }) => {
    const b = (await request.json()) as { repo: string }
    const r = repos[b.repo.replace("https://huggingface.co/", "")]
    if (!r) return fail("Hugging Face will not show this repository without a token: it is private, its terms have to be accepted there first, or it does not exist")
    return json({ repo: b.repo.replace("https://huggingface.co/", ""), revision: commit, license: r.license, gated: !!r.gated, files: r.files.map((f) => ({ ...f, runs_code: canRunCode(f.path) })) })
  }),
  http.post(`${P}/models`, async ({ request, params }) => {
    const b = (await request.json()) as any
    if (db.models.some((m) => m.project_id === params.projectId && m.name === b.name)) return fail(`this project already has a model named ${b.name}`, 409)
    const m = record({ id: crypto.randomUUID(), project_id: params.projectId, stack_id: null, services: [], copies: [], created_at: now(), updated_at: now(), ...made(b) })
    db.models.push(m)
    return json(advance(m), 201)
  }),
  http.get(`${P}/models/:id`, ({ params }) => { const m = find(params.id); return m ? json(advance(m)) : fail("model not found", 404) }),
  http.patch(`${P}/models/:id`, async ({ params, request }) => {
    const m = find(params.id)
    if (!m) return fail("model not found", 404)
    Object.assign(m, made(await request.json()), { updated_at: now() })
    for (const c of m.copies) c.outdated = true
    return json(advance(m))
  }),
  http.delete(`${P}/models/:id`, ({ params }) => { db.models = db.models.filter((m) => m.id !== params.id); return json({ message: "model deleted" }) }),
  http.post(`${P}/models/:id/download`, async ({ params, request }) => {
    const m = find(params.id)
    if (!m) return fail("model not found", 404)
    const b = (await request.json()) as { node_id?: string }
    const node = db.nodes.find((n) => n.id === b.node_id) ?? db.nodes.find((n) => n.mesh_role !== "mesh")!
    let c = m.copies.find((x: DemoRecord) => x.node_id === node.id && !x.outdated)
    if (!c) {
      const total = m.files.reduce((n: number, f: DemoRecord) => n + (f.size_bytes || 5_000_000), 0)
      c = { id: crypto.randomUUID(), node_id: node.id, node_name: node.display_name || node.name, level_id: params.projectId, level_name: "", status: "downloading", outdated: false, bytes_done: 0, bytes_total: total, message: "", last_used_at: now() }
      m.copies.push(c)
    }
    return json(c)
  }),
  http.post(`${P}/models/:id/run`, async ({ params, request }) => {
    const m = find(params.id)
    if (!m) return fail("model not found", 404)
    const b = (await request.json()) as { name?: string }
    const name = b.name || `${m.name}-api`
    if (db.services.some((x) => x.project_id === params.projectId && x.name === name)) return fail("That name is already in use", 409)
    const url = `http://${name}.demo-project.svc.cluster.local:8080`
    const svc = record({
      ...structuredClone(demoServiceApi), id: crypto.randomUUID(), project_id: params.projectId, name, type: "application", image: "ghcr.io/ggml-org/llama.cpp:server-v1.2.0",
      status: "running", deployed_at: now(), ready_path: "/health", ready_start_secs: 900, max_concurrent: 2, max_waiting: 10, max_wait_secs: 120,
    })
    svc.ports = [record({ service_id: svc.id, name: "http", port: 8080, is_http: true, is_primary: true, is_public: false, node_port: 0 })]
    db.services.push(svc)
    const d = record({ service_id: svc.id, status: "success", image: svc.image, build_job_name: "", log: `[demo] Downloaded ${m.name} and checked it`, deployed_at: now() })
    db.deployments.unshift(d)
    m.services.push({ service_id: svc.id, service_name: name, level_id: params.projectId, level_name: "", mount_path: `/models/${m.name}` })
    const group = record({ id: crypto.randomUUID(), project_id: params.projectId, name: `${name} access`, description: `How your apps call ${m.name}. Attach it to an app that does.`, system_managed: false })
    group.items = [["OPENAI_BASE_URL", `${url}/v1`], ["OPENAI_API_KEY", "sk-demo"], ["OPENAI_MODEL", m.name]].map(([key, value]) => record({ group_id: group.id, key, value, is_secret: key === "OPENAI_API_KEY" }))
    db["variable-groups"].push(group)
    m.apis = [...(m.apis ?? []), { service_id: svc.id, name, level_id: params.projectId, url: `${url}/v1`, model: m.name, variable_group_id: group.id, variable_group: group.name }]
    return json({ service_id: svc.id, name, deployment_id: d.id, url: `${url}/v1`, model: m.name, variable_group_id: group.id, variable_group: group.name }, 201)
  }),
  http.get(`${P}/models/:id/run`, ({ params }) => {
    const size = (find(params.id)?.files ?? []).reduce((n: number, f: DemoRecord) => n + f.size_bytes, 0) / 2 ** 20
    const request = Math.floor(size) + 1024
    return json({ memory_request: `${request}Mi`, memory_limit: `${Math.floor(size * 1.25) + 2560}Mi`, notes: request < 8192 ? [] : [{ kind: "no_room", message: "It asks for more memory than any machine has left to give." }] })
  }),
  http.post(`${P}/services/:serviceId/ask-model`, async ({ request }) => {
    const b = (await request.json()) as { message: string }
    return json({ text: `The demo has no model. You said: ${b.message}`, tokens: 12, per_second: 31.4, cut: false })
  }),
  http.get(`${P}/services/:serviceId/model-key/callers`, () => json({ callers })),
  http.post(`${P}/services/:serviceId/model-key`, () => json({ deployment_id: crypto.randomUUID(), callers })),
  http.post(`${P}/models/:id/check`, ({ params }) => {
    const ready = (find(params.id)?.copies ?? []).filter((c: DemoRecord) => c.status === "ready" && !c.outdated)
    for (const c of ready) Object.assign(c, { status: "downloading", bytes_done: 0 })
    return json({ copies: ready.length })
  }),
  http.get(`${P}/services/:serviceId/models`, ({ params }) =>
    json({
      models: db.models.flatMap((m) => m.services.filter((s: DemoRecord) => s.service_id === params.serviceId).map((s: DemoRecord) => ({ model_id: m.id, name: m.name, source: m.source, repo: m.repo, revision: m.revision, size_bytes: 0, mount_path: s.mount_path }))),
      deployed: [],
    })),
  http.put(`${P}/services/:serviceId/models/:id`, async ({ params, request }) => {
    const m = find(params.id)
    const s = db.services.find((x) => x.id === params.serviceId)
    if (!m || !s) return fail("model not found", 404)
    const b = (await request.json()) as { mount_path?: string }
    const mount_path = b.mount_path || `/models/${m.name}`
    if (!/^\/[^/]/.test(mount_path)) return fail("the path must be a full path to a folder, such as /models/auraface")
    m.services = [...m.services.filter((x: DemoRecord) => x.service_id !== s.id), { service_id: s.id, service_name: s.name, level_id: s.project_id, level_name: "", mount_path }]
    return json({ model_id: m.id, service_id: s.id, mount_path })
  }),
  http.delete(`${P}/services/:serviceId/models/:id`, ({ params }) => {
    const m = find(params.id)
    if (m) m.services = m.services.filter((x: DemoRecord) => x.service_id !== params.serviceId)
    return json({ message: "model detached" })
  }),
]
