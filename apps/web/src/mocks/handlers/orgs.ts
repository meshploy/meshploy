import { http, HttpResponse } from "msw"
import { demoAt, demoOrg, demoOrgMember, demoOrgMemberRavi, DEMO_ORG_ID, DEMO_USER_ID } from "../data"
import { db, now, org } from "../state"
import { REAUTH_REQUIRED } from "@/store/reauth-store"
import { demoPools } from "./runners"

// ?features=off starts the demo as a new workspace does, with every feature off.
if (new URLSearchParams(window.location.search).get("features") === "off") Object.assign(org, { runners_enabled: false, previews_enabled: false })

const usedBy = (key: string) => key === "runners" ? demoPools()
  : db["preview-settings"].map((s) => ({ id: s.project_id, name: db.projects.find((p) => p.id === s.project_id)?.name }))

// Whether the demo user confirmed it was them, which removing someone asks for.
let confirmed = false

// Whether the demo user's sessions ended, as the API ends them when they are
// left in no workspace: every request then answers 401 until they sign in.
let signedOut = false

// What the API refuses before the generic CRUD answers: anything once signed
// out, and removing a member or a project without confirming it's them.
export const guardHandlers = [
  http.post("/api/v1/auth/login", () => {
    signedOut = false
  }),
  // Signing in, and what the sign-in page reads, stay open to anyone.
  http.all("/api/v1/*", ({ request }) => {
    const path = new URL(request.url).pathname
    if (signedOut && !path.startsWith("/api/v1/auth/") && !path.startsWith("/api/v1/brand")) return HttpResponse.json({ title: "Unauthorized", status: 401, detail: "valid Bearer token required" }, { status: 401 })
  }),
  http.delete(`/api/v1/orgs/:orgId/members/:userId`, async ({ params, request }) => {
    if (!confirmed) {
      return HttpResponse.json({ title: REAUTH_REQUIRED, status: 403, detail: "confirm it's you: enter a code from your authenticator app, or your password if you do not use two-factor" }, { status: 403 })
    }
    db.members = db.members.filter((m) => m.user_id !== params.userId)
    db.permissions = db.permissions.filter((p) => p.user_id !== params.userId)
    const take = (await request.json().catch(() => ({}))) as { remove_nodes?: string[]; revoke_agent_tokens?: string[] }
    const removed = take.remove_nodes ?? [], revoked = take.revoke_agent_tokens ?? []
    for (const n of db.nodes.filter((n) => n.owner_id === params.userId)) {
      if (n.os === "phone" || removed.includes(n.id)) n.removal_requested_at ??= now()
      n.owner_id = undefined
    }
    for (const t of db.agents.flatMap((a) => a.tokens)) if (revoked.includes(t.id)) t.revoked_at = now()
    signedOut = params.userId === DEMO_USER_ID
    return HttpResponse.json({ removed_nodes: removed, revoked_agent_tokens: revoked })
  }),
  // Deleting a project in production asks too: what giving up shows is the same everywhere.
  http.delete(`/api/v1/orgs/:orgId/projects/:projectId`, ({ params }) => {
    const project = db.projects.find((p) => p.id === params.projectId)
    if (!confirmed && project && !project.parent_project_id) {
      return HttpResponse.json({ title: REAUTH_REQUIRED, status: 403, detail: "confirm it's you" }, { status: 403 })
    }
  }),
  http.post("/api/v1/me/reauth", () => {
    confirmed = true
    return new HttpResponse(null, { status: 204 })
  }),
]

export const orgsHandlers = [
  http.get("/api/v1/orgs", () => HttpResponse.json([demoOrg])),

  http.get(`/api/v1/orgs/:orgId`, () => HttpResponse.json(demoOrg)),

  http.patch(`/api/v1/orgs/:orgId`, () => HttpResponse.json(demoOrg)),

  http.get(`/api/v1/orgs/:orgId/features`, () => HttpResponse.json((["runners", "previews"] as const).map((key) => ({
    key, enabled: org[`${key}_enabled`], used_by: org[`${key}_enabled`] ? usedBy(key) : [],
  })))),
  http.put(`/api/v1/orgs/:orgId/features/:key`, async ({ params, request }) => {
    const key = params.key as "runners" | "previews"
    const { enabled } = await request.json() as { enabled: boolean }
    if (!enabled && usedBy(key).length) return HttpResponse.json({ detail: "still in use" }, { status: 409 })
    org[`${key}_enabled`] = enabled
    return HttpResponse.json(org)
  }),

  http.get(`/api/v1/orgs/:orgId/sandbox`, () => {
    const projects = db.projects
    const byId = new Map(projects.map((p) => [p.id, p]))
    return HttpResponse.json({
      nodes: db.nodes
        .filter((n) => n.k3s_labels?.["meshploy.com/sandbox"] === "true")
        .map((n) => n.name),
      projects: projects.filter((p) => p.sandboxed).map((p) => {
        const parent = p.parent_project_id ? byId.get(p.parent_project_id) : undefined
        return {
          id: p.id,
          project_id: parent?.id ?? p.id,
          name: parent?.name ?? p.name,
          level: parent ? p.env_name : undefined,
          required: false,
        }
      }),
    })
  }),

  http.get(`/api/v1/orgs/:orgId/projects/:projectId/sandbox`, ({ params }) => {
    const project = db.projects.find((p) => p.id === params.projectId)
    return HttpResponse.json({ on: !!project?.sandboxed, required: false })
  }),

  http.put(`/api/v1/orgs/:orgId/projects/:projectId/sandbox`, async ({ params, request }) => {
    const { on } = await request.json() as { on: boolean }
    const project = db.projects.find((p) => p.id === params.projectId)
    if (project) project.sandboxed = on
    return HttpResponse.json({ on, required: false })
  }),

  http.get(`/api/v1/orgs/:orgId/members`, () =>
    HttpResponse.json([demoOrgMember, demoOrgMemberRavi])
  ),

  http.post(`/api/v1/orgs/:orgId/members`, () =>
    HttpResponse.json(demoOrgMember)
  ),

  http.patch(`/api/v1/orgs/:orgId/members/:userId`, () =>
    new HttpResponse(null, { status: 204 })
  ),

  http.post(`/api/v1/orgs/:orgId/members/:userId/reset-totp`, () => {
    demoOrgMemberRavi.totp_enabled = false
    return new HttpResponse(null, { status: 204 })
  }),

  http.delete(`/api/v1/orgs/:orgId/members/:userId`, () =>
    new HttpResponse(null, { status: 204 })
  ),

  http.get(`/api/v1/orgs/:orgId/invitations`, () => HttpResponse.json([])),

  http.post(`/api/v1/orgs/:orgId/invitations`, () =>
    HttpResponse.json({
      id: "00000000-0000-0000-0000-000000000030",
      org_id: DEMO_ORG_ID,
      email: "invited@example.com",
      role: "member",
      expires_at: demoAt(30 * 86_400_000),
    })
  ),
]
