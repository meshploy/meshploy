import { http, HttpResponse } from "msw"
import { REAUTH_REQUIRED } from "@/store/reauth-store"
import type { K3sSettings, K3sStatus } from "../../lib/api/system"
import { demoAt } from "../data"

// The demo's cluster has a k3s patch to take, and taking it plays the upgrade.
// ?k3s= starts it elsewhere: reboot, failed, refused (what blocks it is the
// request's own answer), late (a machine that did not catch up), blocked (the
// patch did not start that night), confirm (it's you), silent (no report), off
// (the updater is off), member, member-catchup, starting (the gateway took the request and has
// not started), lost (it never did), stuck (not every machine went back), stuck-minor (nor the gateway, from
// another minor), stuck-worker (from another minor too, but only worker-1 did
// not), old (no validated release can be reached),
// catchup (one machine is being brought to the release) or unread (the status
// cannot be read).
const [OLD, FROM, TO] = ["v1.36.8+k3s1", "v1.37.3+k3s1", "v1.37.4+k3s1"]
const start = new URLSearchParams(window.location.search).get("k3s") ?? "ready"
const MIN = 60_000

const settings: K3sSettings = { auto: false, hour: 3 }
let scene = start
let polls = 0

const run = (over: Partial<NonNullable<K3sStatus["run"]>>) => ({
  id: "run-1", state: "succeeded", step: "", from: FROM, to: TO, finished_at: demoAt(-3 * MIN), error: "", rolled_back: false,
  server_moved: true, moved: ["worker-1"], log: ["03:00:04 Updating the server", "03:00:47 Updating worker-1"], ...over,
})

function status(asked: string | null): K3sStatus {
  if (scene === "silent") return { owner: true, enabled: true, pending: false, live: false }
  // Each poll of a running upgrade is one step of it. At the first, the host
  // agent started it and it has written nothing down yet.
  if (scene === "running" && ++polls > 4) scene = "reboot"
  const live = scene === "running" && polls > 1 || scene === "catchup"
  const moved = scene === "reboot"
  const release = moved || scene === "stuck-minor" ? TO : scene === "stuck-worker" ? OLD : FROM
  const report = { checked_at: demoAt(-MIN), current: release, next: release === TO || scene === "old" ? undefined : TO, too_old_for: scene === "old" ? "v1.39.1+k3s1" : undefined }
  if (scene.startsWith("member")) {
    const catchup = scene === "member-catchup"
    return { owner: false, enabled: true, pending: false, live: catchup, report: { ...report, settings: { auto: false, hour: 0 } },
      run: catchup ? run({ state: "running", catch_up: { machine: "" }, moved: undefined, log: undefined }) : undefined }
  }
  return {
    owner: true,
    enabled: true,
    pending: false,
    live,
    request: scene === "refused" && polls ? { state: "failed", error: "A build is running." }
      : scene === "starting" && asked ? { state: "succeeded", finished_at: demoAt(0) }
      : scene === "lost" && asked ? { state: "succeeded", finished_at: demoAt(-5 * MIN) }
      : scene === "running" ? { state: "succeeded", finished_at: demoAt(0) } : undefined,
    report: {
      ...report,
      settings: scene === "blocked" ? { auto: true, hour: 3 } : { ...settings },
      night_blocked: scene === "blocked" ? "Not enough disk: 300 MB free, 1100 MB needed." : undefined,
      updater_off: scene === "off",
      machines: [
        { name: "gateway", server: true, version: release, online: true },
        { name: "worker-1", server: false, version: scene.startsWith("stuck") ? TO : release, online: true },
        { name: "worker-2", server: false, version: FROM, online: false },
      ],
      reboot: moved ? ["gateway"] : [],
      behind: moved ? ["worker-2"] : scene === "late" ? ["worker-1"] : [],
    },
    run: scene === "catchup" ? run({ state: "running", catch_up: { machine: "worker-1" } })
      : scene === "stuck" ? run({ state: "failed", error: `the server: not ready on ${TO}\nworker-1 did not go back: no space left on device`, failed_on: "gateway" })
      : scene === "stuck-minor" ? run({ state: "failed", from: OLD, moved: [], stranded: true, error: `the server: not ready on ${TO}\nthe server did not go back: no space left on device`, failed_on: "gateway" })
      : scene === "stuck-worker" ? run({ state: "failed", from: OLD, moved: ["worker-1", "worker-2"], error: `worker-2: not ready on ${TO}\nworker-1 did not go back: no space left on device`, failed_on: "worker-2" })
      : live ? run({ state: "running", finished_at: "", moved: polls > 2 ? ["worker-1"] : [] })
      : scene === "checking" ? run({ finished_at: demoAt(0) })
      : scene === "late" ? run({ error: "worker-1 stays on v1.36.8+k3s1: no space left on device", failed_on: "worker-1" })
      : moved ? run({})
      : scene === "failed" ? run({ state: "failed", rolled_back: true, error: "worker-1: not ready on v1.37.4+k3s1", failed_on: "worker-1" })
      : undefined,
  }
}

export const k3sHandlers = [
  http.get("/api/v1/system/k3s", ({ request }) =>
    scene === "unread" ? new HttpResponse(null, { status: 500 }) : HttpResponse.json(status(new URL(request.url).searchParams.get("request")))),
  http.post("/api/v1/system/k3s/upgrade", () => {
    if (scene === "confirm") return HttpResponse.json({ title: REAUTH_REQUIRED, status: 403, detail: "confirm it's you" }, { status: 403 })
    if (scene === "refused") polls = 1
    else if (scene !== "starting" && scene !== "lost") [scene, polls] = ["running", 0]
    return HttpResponse.json({ request: "upgrade" }, { status: 202 })
  }),
  http.put("/api/v1/system/k3s/settings", async ({ request }) => {
    Object.assign(settings, await request.json())
    return HttpResponse.json({ request: "settings" }, { status: 202 })
  }),
]
