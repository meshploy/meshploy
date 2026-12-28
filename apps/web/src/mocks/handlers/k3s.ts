import { http, HttpResponse } from "msw"
import type { K3sSettings, K3sStatus } from "../../lib/api/system"
import { demoAt } from "../data"

// The demo's cluster has a k3s patch to take, and taking it plays the upgrade.
// ?k3s= starts it elsewhere: reboot, failed, refused (what blocks it is the
// request's own answer), off (the updater is off) or member.
const [FROM, TO] = ["v1.37.3+k3s1", "v1.37.4+k3s1"]
const start = new URLSearchParams(window.location.search).get("k3s") ?? "ready"
const MIN = 60_000

const settings: K3sSettings = { auto: false, hour: 3 }
let scene = start
let polls = 0

const run = (over: Partial<NonNullable<K3sStatus["run"]>>) => ({
  state: "succeeded", step: "", from: FROM, to: TO, finished_at: demoAt(-3 * MIN), error: "", rolled_back: false,
  server_moved: true, moved: ["worker-1"], log: ["03:00:04 Updating the server", "03:00:47 Updating worker-1"], ...over,
})

function status(): K3sStatus {
  // Each poll of a running upgrade is one step of it.
  if (scene === "running" && ++polls > 3) scene = "reboot"
  const moved = scene === "reboot"
  const release = moved ? TO : FROM
  const report = { checked_at: demoAt(-MIN), current: release, next: moved ? undefined : TO }
  if (scene === "member") return { owner: false, enabled: true, pending: false, live: false, report: { ...report, settings: { auto: false, hour: 0 } } }
  return {
    owner: true,
    enabled: true,
    pending: false,
    live: scene === "running",
    request: scene === "refused" && polls ? { state: "failed", error: "A build is running." } : undefined,
    report: {
      ...report,
      settings: { ...settings },
      updater_off: scene === "off",
      machines: [
        { name: "gateway", server: true, version: release, online: true },
        { name: "worker-1", server: false, version: release, online: true },
        { name: "worker-2", server: false, version: FROM, online: false },
      ],
      reboot: moved ? ["gateway"] : [],
      behind: moved ? ["worker-2"] : [],
    },
    run: scene === "running" ? run({ state: "running", finished_at: "", moved: polls > 1 ? ["worker-1"] : [] })
      : moved ? run({})
      : scene === "failed" ? run({ state: "failed", rolled_back: true, error: "worker-1: not ready on v1.37.4+k3s1" })
      : undefined,
  }
}

export const k3sHandlers = [
  http.get("/api/v1/system/k3s", () => HttpResponse.json(status())),
  http.post("/api/v1/system/k3s/upgrade", () => {
    if (scene === "refused") polls = 1
    else [scene, polls] = ["running", 0]
    return HttpResponse.json({ request: "upgrade" }, { status: 202 })
  }),
  http.put("/api/v1/system/k3s/settings", async ({ request }) => {
    Object.assign(settings, await request.json())
    return HttpResponse.json({ request: "settings" }, { status: 202 })
  }),
]
