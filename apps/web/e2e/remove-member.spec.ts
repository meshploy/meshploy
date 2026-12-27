import type { Page } from "@playwright/test"
import { test, expect, loginAsDemo, goto } from "./fixtures"

const RAVI = "00000000-0000-0000-0000-000000000011"
const RAVI_LAPTOP = "00000000-0000-0000-0000-000000000013"
const DEMO = "00000000-0000-0000-0000-000000000002"
const PROJECT = "/projects/00000000-0000-0000-0000-000000000003"

type Reply = { ends: string; method?: string; status?: number; body?: unknown; role?: string }

/**
 * Has the API answer requests (GETs, but for `method`) whose path ends with `ends` its own way: a status and
 * body, or, with `role`, the list of members with the demo user in that role.
 */
async function answer(page: Page, ...replies: Reply[]) {
  const install = ({ replies, DEMO }: { replies: Reply[]; DEMO: string }) => {
    const real = window.fetch
    window.fetch = async (input, init) => {
      const path = new URL(String(input), location.href).pathname
      const reply = replies.find((r) => path.endsWith(r.ends) && (init?.method ?? "GET") === (r.method ?? "GET"))
      if (!reply) return real(input, init)
      if (!reply.role) return Response.json(reply.body ?? { detail: "refused" }, { status: reply.status ?? 200 })
      const members = await (await real(input, init)).json()
      return Response.json(members.map((m: { user_id: string }) => (m.user_id === DEMO ? { ...m, role: reply.role } : m)))
    }
  }
  await page.addInitScript(install, { replies, DEMO })
  // And on the page already open, once there is one.
  if (page.url().startsWith("http")) await page.evaluate(install, { replies, DEMO })
}

const ACME = [{ id: "00000000-0000-0000-0000-0000000000ac", name: "Acme", slug: "acme" }]
const comeBackToTheTab = (page: Page) => page.evaluate(() => { window.dispatchEvent(new Event("visibilitychange")) })
const lostIt = (page: Page) => page.getByRole("heading", { name: "You no longer have access to Demo Org" })

test("removing a member asks you to confirm it's you, and takes what was chosen with them", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/users/${RAVI}`)
  await page.getByRole("button", { name: "Remove ravi…" }).click()

  const dialog = page.getByRole("dialog", { name: "Remove ravi from the workspace?" })
  await expect(dialog.getByRole("checkbox", { name: /ravi-laptop/ })).toBeChecked()
  // One already leaving the mesh is nothing left to choose.
  await expect(dialog.getByText("ravi-old-mac")).toHaveCount(0)
  await expect(dialog).toContainText("Their phones leave the network with them")
  // A shell already open is not cut, so it is not promised to be.
  await expect(dialog).toContainText("A terminal already open stays open until it is closed")
  await expect(dialog).toContainText("a TCP port forwarded to one is paused")
  await expect(dialog).toContainText("not given back if they are invited again")
  await expect(dialog).toContainText("If this is their only workspace, they are also signed out of the console and the CLI everywhere.")
  await dialog.getByRole("checkbox", { name: /CI pipeline/ }).uncheck()

  const removed = page.waitForRequest((r) => r.method() === "DELETE" && r.url().endsWith(`/members/${RAVI}`))
  await dialog.getByRole("button", { name: "Remove ravi", exact: true }).click()

  const confirm = page.getByRole("dialog", { name: "Confirm it's you" })
  // A password and a code are two fields: a password of six digits is a password.
  // The demo user has no two-factor, so there is no code to give.
  await expect(confirm.getByLabel("Code from your authenticator app")).toHaveCount(0)
  await confirm.getByLabel("Password", { exact: true }).fill("123456")
  const reauth = page.waitForRequest((r) => r.url().endsWith("/api/v1/me/reauth"))
  await confirm.getByRole("button", { name: "Confirm" }).click()
  expect((await reauth).postDataJSON()).toEqual({ password: "123456" })

  await expect(page).toHaveURL(/\/users$/)
  await expect(page.getByRole("row", { name: /ravi@example.com/ })).toHaveCount(0)
  expect((await removed).postDataJSON()).toEqual({ remove_nodes: [RAVI_LAPTOP], revoke_agent_tokens: [] })
})

test("an agent token left checked is sent to be revoked", async ({ page }) => {
  await answer(page, { ends: "/agents", body: [{ id: "a-1", name: "bot", role: "member", tokens: [{ id: "t-ci", name: "ci", token_prefix: "magt-1", created_by: RAVI }] }] })
  await loginAsDemo(page)
  await goto(page, `/users/${RAVI}`)
  await page.getByRole("button", { name: "Remove ravi…" }).click()
  const dialog = page.getByRole("dialog", { name: "Remove ravi from the workspace?" })
  await expect(dialog.getByRole("checkbox", { name: /ci/ })).toBeChecked()
  const removed = page.waitForRequest((r) => r.method() === "DELETE" && r.url().endsWith(`/members/${RAVI}`))
  await dialog.getByRole("button", { name: "Remove ravi", exact: true }).click()
  expect((await removed).postDataJSON()).toEqual({ remove_nodes: [RAVI_LAPTOP], revoke_agent_tokens: ["t-ci"] })
})

// Read as empty, a list that failed would leave a machine or a token behind unsaid.
for (const ends of ["/agents", "/nodes"])
  test(`nobody is removed while ${ends} cannot be listed`, async ({ page }) => {
    await answer(page, { ends, status: 502 })
    await loginAsDemo(page)
    await goto(page, `/users/${RAVI}`)
    await page.getByRole("button", { name: "Remove ravi…" }).click()
    const dialog = page.getByRole("dialog", { name: "Remove ravi from the workspace?" })
    // Shown once the query gave up on its retries.
    await expect(dialog.getByRole("alert")).toContainText("nothing can be removed yet", { timeout: 15_000 })
    await expect(dialog.getByRole("button", { name: "Remove ravi", exact: true })).toBeDisabled()
    await expect(dialog.getByRole("button", { name: "Try again" })).toBeVisible()
  })

test("a plain member leaves from their account, told their agent tokens may remain", async ({ page }) => {
  await answer(page, { ends: "/members", role: "member" }, { ends: "/agents", status: 403 })
  await loginAsDemo(page)
  await goto(page, "/account")
  await page.getByRole("button", { name: "Leave the workspace…" }).click()
  const dialog = page.getByRole("dialog", { name: "Leave Demo Org?" })
  await expect(dialog).toContainText("If you created agent tokens here, they keep working")
  const left = page.waitForRequest((r) => r.method() === "DELETE" && r.url().endsWith(`/members/${DEMO}`))
  await dialog.getByRole("button", { name: "Leave the workspace" }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByLabel("Password", { exact: true }).fill("password")
  await page.getByRole("button", { name: "Confirm", exact: true }).click()
  expect((await left).postDataJSON()).toEqual({ remove_nodes: [], revoke_agent_tokens: [] })
  // The console starts again, in a demo that forgets on reload that they left.
  await expect(page).not.toHaveURL(/\/account$/)
})

test("someone who leaves carries on in their other workspace, not told they were removed", async ({ page }) => {
  await answer(page, { ends: "/members", role: "member" }, { ends: "/agents", status: 403 })
  await loginAsDemo(page)
  await goto(page, "/account")
  await page.getByRole("button", { name: "Leave the workspace…" }).click()
  // Still in another workspace, they stay signed in, unlike in the demo's only one.
  await answer(page, { ends: "/api/v1/orgs", body: ACME }, { ends: `/members/${DEMO}`, method: "DELETE", body: { removed_nodes: [], revoked_agent_tokens: [] } })
  await page.getByRole("dialog", { name: "Leave Demo Org?" }).getByRole("button", { name: "Leave the workspace" }).click()
  await expect(page).toHaveURL(/:\d+\/$/)
  await expect(page.getByText("Acme").first()).toBeVisible({ timeout: 20_000 })
  await expect(lostIt(page)).toHaveCount(0)
})

test("an admin is offered to remove a member, not another admin", async ({ page }) => {
  const member = (id: string, name: string, role: string) => ({ id: `m-${id}`, user_id: id, user_name: name, user_email: `${name}@example.com`, role })
  await answer(page, { ends: "/members", body: [member(DEMO, "demo", "admin"), member("u-ann", "ann", "admin"), member("u-bob", "bob", "member")] })
  await loginAsDemo(page)
  await goto(page, "/users/u-bob")
  await expect(page.getByRole("button", { name: "Remove bob…" })).toBeVisible()
  await goto(page, "/users/u-ann")
  await expect(page.getByRole("heading", { name: "ann" })).toBeVisible()
  await expect(page.getByRole("button", { name: "Remove ann…" })).toHaveCount(0)
})

test("a refused removal reads again what is theirs", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/users/${RAVI}`)
  await page.getByRole("button", { name: "Remove ravi…" }).click()
  const dialog = page.getByRole("dialog", { name: "Remove ravi from the workspace?" })
  await expect(dialog.getByRole("checkbox", { name: /ravi-laptop/ })).toBeChecked()
  // Another admin removed the laptop meanwhile.
  await answer(page, { ends: "/nodes", body: [] }, { ends: `/members/${RAVI}`, method: "DELETE", status: 422 })
  await dialog.getByRole("button", { name: "Remove ravi", exact: true }).click()
  await expect(dialog.getByRole("alert")).toContainText("refused")
  await expect(dialog.getByRole("checkbox", { name: /ravi-laptop/ })).toHaveCount(0)
})

test("someone removed is gone from Access, and what was chosen went with them", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/access")
  await page.getByRole("link", { name: "ravi", exact: true }).first().click()
  await page.getByRole("button", { name: "Remove ravi…" }).click()
  await page.getByRole("dialog", { name: "Remove ravi from the workspace?" }).getByRole("button", { name: "Remove ravi", exact: true }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByLabel("Password", { exact: true }).fill("password")
  const read = page.waitForRequest((r) => r.url().endsWith("/access/rules"))
  await page.getByRole("button", { name: "Confirm", exact: true }).click()
  await expect(page).toHaveURL(/\/users$/)
  await page.getByRole("link", { name: "Access" }).first().click()
  await read
  await expect(page.getByRole("link", { name: "ravi", exact: true })).toHaveCount(0)
  // Leaving the mesh, and revoked, in the demo as for real.
  const now = await page.evaluate(async () => {
    const base = `/api/v1/orgs/${JSON.parse(localStorage.getItem("meshploy-org")!).state.currentOrg.id}`
    const [nodes, agents] = await Promise.all(["nodes", "agents"].map(async (p) => (await fetch(`${base}/${p}`)).json()))
    return { leaving: nodes.find((n: { name: string }) => n.name === "ravi-laptop").removal_requested_at, revoked: agents[0].tokens[0].revoked_at }
  })
  expect(now).toEqual({ leaving: expect.any(String), revoked: expect.any(String) })
})

test("the owner is not offered to leave, nor an agent to be removed", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/account")
  await expect(page.getByRole("button", { name: "Update password" })).toBeVisible()
  await expect(page.getByRole("button", { name: "Leave the workspace…" })).toHaveCount(0)

  await answer(page, { ends: "/members", body: [
    { id: "m-1", user_id: DEMO, user_name: "demo", user_email: "demo@meshploy.com", role: "owner" },
    { id: "m-2", user_id: "a-bot", user_name: "deploy-bot", user_email: "", role: "member" },
  ] })
  await goto(page, "/users/a-bot")
  await expect(page.getByRole("heading", { name: "deploy-bot" })).toBeVisible()
  await expect(page.getByRole("button", { name: "Remove deploy-bot…" })).toHaveCount(0)
})

test("giving up on confirming it's you leaves the removal as it was, with no error", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/users/${RAVI}`)
  await page.getByRole("button", { name: "Remove ravi…" }).click()
  const dialog = page.getByRole("dialog", { name: "Remove ravi from the workspace?" })
  await dialog.getByRole("button", { name: "Remove ravi", exact: true }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByRole("button", { name: "Cancel" }).click()

  // Once the request has given up, the dialog is as it was before.
  await expect(dialog.getByRole("button", { name: "Remove ravi", exact: true })).toBeEnabled()
  await expect(dialog.getByRole("alert")).toHaveCount(0)
})

test("someone removed from their last workspace is signed out, and told so when they sign in again", async ({ page }) => {
  await loginAsDemo(page)
  // Removed from the demo workspace behind the console's back, as by an admin elsewhere.
  await page.evaluate(async () => {
    const org = JSON.parse(localStorage.getItem("meshploy-org") ?? "{}").state?.currentOrg?.id
    await fetch("/api/v1/me/reauth", { method: "POST", body: "{}" })
    await fetch(`/api/v1/orgs/${org}/members/00000000-0000-0000-0000-000000000002`, { method: "DELETE" })
  })
  // With no workspace left their sessions end: the page for those in none,
  // opened with the ended one, sends them to sign in rather than failing.
  await page.evaluate(() => window.history.pushState({}, "", "/no-workspace"))
  await page.evaluate(() => window.dispatchEvent(new PopStateEvent("popstate")))
  await expect(page).toHaveURL(/\/login/)
  await expect(page.getByText("Something went wrong")).toHaveCount(0)

  await page.getByRole("button", { name: "Sign in" }).click()
  await expect(page).toHaveURL(/\/no-workspace$/)
  await expect(page.getByRole("heading", { name: "You're not in any workspace" })).toBeVisible()
  await expect(page.getByText("Ask an admin of the workspace for an invitation")).toBeVisible()
  await page.getByRole("button", { name: "Sign out" }).click()
  await expect(page).toHaveURL(/\/login/)
})

test("someone still in a workspace never sees the page for those in none", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/no-workspace")
  await expect(page).not.toHaveURL(/\/no-workspace$/)
  await expect(page.getByRole("heading", { name: "You're not in any workspace" })).toHaveCount(0)
})

test("someone removed from the workspace they were in chooses another", async ({ page }) => {
  await loginAsDemo(page)
  // They were working in Acme, which the API no longer lists for them.
  await page.evaluate(() => {
    const saved = JSON.parse(localStorage.getItem("meshploy-org") ?? "{}")
    saved.state.currentOrg = { id: "00000000-0000-0000-0000-0000000000ac", name: "Acme", slug: "acme" }
    localStorage.setItem("meshploy-org", JSON.stringify(saved))
  })
  await goto(page, "/projects")

  await expect(page.getByRole("heading", { name: "You no longer have access to Acme" })).toBeVisible()
  await expect(page.getByRole("heading", { name: "Projects", level: 1 })).toHaveCount(0)
  await page.getByRole("button", { name: "Demo Org" }).click()
  await expect(page.getByRole("heading", { name: "You no longer have access to Acme" })).toHaveCount(0)
  // Home, since the page they were on may name something of Acme's.
  await expect(page).toHaveURL(/:\d+\/$/)
  await expect(page.getByText("Demo Org").first()).toBeVisible()
})

test("someone removed while using the console is told at the first refusal", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects")
  await expect(page.getByRole("heading", { name: "Projects", level: 1 })).toBeVisible()
  await answer(page, { ends: "/api/v1/orgs", body: ACME }, { ends: "/domains", status: 403 })
  // Moving on in the same tab, without leaving it.
  await page.getByRole("link", { name: "Domains" }).first().click()
  await expect(lostIt(page)).toBeVisible()
  await expect(page.getByText("You were removed")).toHaveCount(0)
})

test("the card shows over an open database, and another workspace opens on its home", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `${PROJECT}/services/00000000-0000-0000-0000-000000000008/overview`)
  await page.getByRole("button", { name: "Open Explorer" }).click()
  await expect(page.getByPlaceholder("SELECT * FROM ...")).toBeVisible()
  await answer(page, { ends: "/api/v1/orgs", body: ACME })
  await comeBackToTheTab(page)
  await expect(lostIt(page)).toBeVisible()
  await expect(page.getByPlaceholder("SELECT * FROM ...")).toBeHidden()
  await page.getByRole("button", { name: "Acme" }).last().click()
  await expect(lostIt(page)).toHaveCount(0)
  await expect(page).toHaveURL(/:\d+\/$/)
  await expect(page.getByPlaceholder("SELECT * FROM ...")).toBeHidden()
})

test("someone in no workspace still reaches their account", async ({ page }) => {
  await loginAsDemo(page)
  await answer(page, { ends: "/api/v1/orgs", body: [] })
  await goto(page, "/projects")
  await expect(page).toHaveURL(/\/no-workspace$/)
  await page.getByRole("button", { name: "Your account" }).click()
  await expect(page.getByRole("button", { name: "Update password" })).toBeVisible()
  await expect(page).toHaveURL(/\/account$/)
})

test("giving up on confirming it's you shows nothing failed, wherever it was asked", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000040/settings")
  await page.getByPlaceholder("experiments").fill("experiments")
  await page.getByRole("button", { name: "Delete project" }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByRole("button", { name: "Cancel" }).click()

  await expect(page.getByRole("button", { name: "Delete project" })).toBeEnabled()
  await expect(page.getByText("Cancelled")).toHaveCount(0)
})
