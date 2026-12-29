import { test, expect, loginAsDemo, goto } from "./fixtures"

const AGENT = "00000000-0000-0000-0000-000000000044"

test("a new key shows what its agent can do, and ends in 90 days unless told otherwise", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/connectors")
  await page.getByRole("button", { name: "New key" }).last().click()
  const dialog = page.getByRole("dialog", { name: "New key" })
  const can = dialog.getByRole("table", { name: "What this agent can do" })

  const sensitive = dialog.getByRole("list", { name: "Sensitive actions" }).getByRole("listitem")
  const erase = sensitive.filter({ hasText: "Erase or overwrite data" })
  const machine = sensitive.filter({ hasText: "Add or remove a machine" })
  await expect(erase).toContainText("No, needs “delete” outside production")
  await expect(machine).toContainText("No, admin agents only")
  await dialog.getByRole("button", { name: "admin", exact: true }).click()
  await expect(erase).toContainText("Everywhere but production")
  await expect(machine).toContainText("Yes")
  // Only what an app connected as it may not do says so.
  await expect(erase).not.toContainText("connected app")
  await expect(machine).toContainText("With a key, not from a connected app")
  await expect(dialog.getByRole("list", { name: "The rest of the workspace" }).getByRole("listitem").filter({ hasText: "Members and agents" })).toContainText("Can see, and take access away")
  // What is a person's alone is no row an agent is allowed.
  await expect(sensitive.filter({ hasText: "Remove a member" })).toHaveCount(0)
  await expect(dialog.getByText(/^Only a person can: .*remove a member/)).toBeVisible()
  // Switching the role moves nothing: the same columns either way.
  const columns = () => can.locator("th").evaluateAll((ths) => ths.map((th) => th.getBoundingClientRect().width))
  await page.waitForFunction(() => document.getAnimations().every((a) => a.playState !== "running"))
  const asAdmin = await columns()
  await dialog.getByRole("button", { name: "member", exact: true }).click()
  expect(await columns()).toEqual(asAdmin)
  await dialog.getByRole("button", { name: "admin", exact: true }).click()

  await expect(dialog.getByText(/^Ends /)).toBeVisible()
  await dialog.getByPlaceholder("ci-deploy").fill("offboarding")
  const created = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/agents"))
  await dialog.getByRole("button", { name: "Create key" }).click()
  const body = (await created).postDataJSON()
  expect(body.role).toBe("admin")
  const days = (new Date(body.expires_at).getTime() - Date.now()) / 864e5
  expect(Math.round(days)).toBe(90)
})

test("a key can end on a date of one's own", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/connectors")
  await page.getByRole("button", { name: "New key" }).last().click()
  const dialog = page.getByRole("dialog", { name: "New key" })
  await dialog.getByRole("combobox", { name: "Expires" }).click()
  await page.getByRole("option", { name: "Custom date…" }).click()
  await dialog.getByPlaceholder("ci-deploy").fill("ci")
  // No date yet is no key that never ends: it waits for one.
  await expect(dialog.getByRole("button", { name: "Create key" })).toBeDisabled()
  await expect(dialog.getByText("Pick the day it ends")).toBeVisible()
  await dialog.getByLabel("Expiry date").fill("2030-06-30")
  const created = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/agents"))
  await dialog.getByRole("button", { name: "Create key" }).click()
  // The day picked is one where they are, not in UTC.
  expect(new Date((await created).postDataJSON().expires_at)).toEqual(new Date("2030-06-30T00:00"))
})

test("an agent's page changes nothing until Save", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const can = page.getByRole("table", { name: "What this agent can do" })
  await expect(page.getByRole("listitem").filter({ hasText: "Nodes and domains" })).toContainText("Can see only")
  const sent = sentGrants(page)
  await can.getByRole("button", { name: "Grant deploy on Demo Project" }).click()
  await page.getByRole("button", { name: "Reset", exact: true }).click()
  await expect(can.getByRole("button", { name: "Grant deploy on Demo Project" })).toBeVisible()
  expect(sent).toEqual([])

  // What a right opens shows as it is ticked: data is erased below production only.
  const erase = page.getByRole("listitem").filter({ hasText: "Erase or overwrite data" })
  await expect(erase).toContainText("No, needs “delete” outside production")
  await can.getByRole("button", { name: "Grant delete on Demo Project" }).click()
  await expect(erase).toContainText("Where it can delete, except production")
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent.map((s) => s.body)).toMatchObject([{ resource_type: "project", action: "delete" }])
})

test("an agent's page shows a CI that deploys with one of its keys", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  await page.getByRole("combobox").filter({ hasText: "Claude Code" }).click()
  await page.getByRole("option", { name: "GitHub Actions (CI)" }).click()
  const snippet = page.locator("pre").filter({ hasText: "runs-on" })
  await expect(snippet).toContainText("MESHPLOY_TOKEN: ${{ secrets.MESHPLOY_TOKEN }}")
  await expect(snippet).toContainText("MESHPLOY_URL: https://api.demo.meshploy.app")
  await expect(snippet).not.toContainText("/mcp")
  await expect(snippet).toContainText("meshploy service deploy api --project shop-staging --wait")
  await expect(page.getByText("as the repository secret MESHPLOY_TOKEN")).toBeVisible()
  await expect(page.getByText("grant the agent view and deploy")).toBeVisible()
  await expect(page.getByText("turn auto-deploy off")).toBeVisible()
})

test("the CI's address is the one the server gives, and an MCP client's the console's", async ({ page }) => {
  // The demo's server is on the stable channel; this one is on edge.
  await page.addInitScript(() => {
    const real = window.fetch
    window.fetch = async (input, init) => {
      const res = await real(input, init)
      if (!String(input).endsWith("/system/version")) return res
      return Response.json({ ...(await res.json()), channel: "edge" })
    }
  })
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const mcp = page.getByText(`${new URL(page.url()).origin}/mcp`, { exact: true })
  await expect(mcp).toBeVisible()
  await page.getByRole("combobox").filter({ hasText: "Claude Code" }).click()
  await page.getByRole("option", { name: "GitHub Actions (CI)" }).click()
  await expect(page.getByText("https://api.demo.meshploy.app", { exact: true })).toBeVisible()
  await expect(page.locator("pre").filter({ hasText: "runs-on" })).toContainText("--edge")
  await page.getByRole("combobox").filter({ hasText: "GitHub Actions" }).click()
  await page.getByRole("option", { name: "Claude Code" }).click()
  await expect(mcp).toBeVisible()
})

test("an agent's page shows what is granted on a single service, changed on the service's Permissions tab", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/connectors")
  // Granted on the api service alone, as from the service's Permissions tab
  // (in the page: the demo forgets everything on a reload).
  await page.evaluate(async (agent) => {
    const org = JSON.parse(localStorage.getItem("meshploy-org") ?? "{}").state?.currentOrg?.id
    await fetch(`/api/v1/orgs/${org}/members/${agent}/permissions`, {
      method: "POST",
      body: JSON.stringify({ resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000006", action: "deploy" }),
    })
  }, AGENT)
  await page.getByRole("link", { name: /Deployment assistant/ }).click()

  const can = page.getByRole("table", { name: "What this agent can do" })
  const project = can.getByRole("row", { name: /Demo Project/ })
  await expect(project.getByRole("img", { name: "granted on some of it: api" })).toBeVisible()
  await project.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  // Each environment folds by itself, folded at first.
  await expect(can.getByRole("row", { name: /api service/ })).toHaveCount(0)
  await can.getByRole("button", { name: "Show what is in production of Demo Project" }).click()
  const api = can.getByRole("row", { name: /api service/ })
  await expect(api.getByRole("img", { name: "allowed", exact: true })).toBeVisible()
  // Everything in the project is listed: view comes from the project, deploy is api's alone, the rest can be ticked.
  const web = can.getByRole("row", { name: /web service/ })
  await expect(web.getByRole("img", { name: "allowed, from the project" })).toBeVisible()
  await expect(web.getByRole("button", { name: "Grant deploy on web" })).toBeVisible()
  await expect(can.getByRole("row", { name: /postgres database/ })).toBeVisible()
  // The chevron unfolds; the name beside it opens the project.
  await expect(project.getByRole("link", { name: "Demo Project" })).toHaveAttribute("href", "/projects/00000000-0000-0000-0000-000000000003")

  // Changed where a member's is: on the service's Permissions tab, which lists the agent.
  await api.getByRole("link", { name: "api" }).click()
  await expect(page).toHaveURL(/\/services\/00000000-0000-0000-0000-000000000006\/permissions$/)
  await expect(page.getByText("Deployment assistant").first()).toBeVisible()
})

test("what an agent may do inside levels counts, and what is an owner's is not offered", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/connectors")
  await page.evaluate(async (agent) => {
    const org = JSON.parse(localStorage.getItem("meshploy-org") ?? "{}").state?.currentOrg?.id
    const grant = (resource_type: string, resource_id: string, action: string) =>
      fetch(`/api/v1/orgs/${org}/members/${agent}/permissions`, { method: "POST", body: JSON.stringify({ resource_type, resource_id, action }) })
    await grant("service", "00000000-0000-0000-0000-000000000006", "delete")
    await grant("project", "00000000-0000-0000-0000-0000000000b1", "view")
    await grant("project", "00000000-0000-0000-0000-0000000000b1", "update")
  }, AGENT)
  await page.getByRole("link", { name: /Deployment assistant/ }).click()

  const can = page.getByRole("table", { name: "What this agent can do" })
  // Delete on a production service alone erases nothing: a person confirms there. Update on a level opens its terminals.
  const sensitive = page.getByRole("list", { name: "Sensitive actions" }).getByRole("listitem")
  await expect(sensitive.filter({ hasText: "Erase or overwrite data" })).toContainText("No, needs “delete” outside production")
  await expect(sensitive.filter({ hasText: "Open a terminal in a service" })).toContainText("Where it can update, except production")
  await can.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  // A level is a heading of its own, with what is granted on the whole of it, then its resources.
  const staging = can.getByRole("row", { name: /what is in staging of Demo Project/ })
  await expect(staging.getByRole("img", { name: "allowed, from the project" })).toBeVisible()
  await expect(staging.getByRole("link", { name: "staging" })).toHaveAttribute("href", "/projects/00000000-0000-0000-0000-0000000000b1")

  // No agent deletes the workspace or turns the mesh policy off: an owner does.
  await expect(sensitive.filter({ hasText: "Delete the workspace" })).toHaveCount(0)
  await expect(page.getByText(/mesh policy/)).toHaveCount(0)
})

test("a project granted on the agent's page shows on its services' Access tab at once", async ({ page }) => {
  await loginAsDemo(page)
  // The tab seen first, before the grant: what it showed must not stay.
  await goto(page, "/projects/00000000-0000-0000-0000-000000000040/services/00000000-0000-0000-0000-000000000501/permissions")
  await expect(page.getByText(/No one besides owners and admins/)).toBeVisible()
  await page.getByRole("link", { name: "Connectors" }).first().click()
  await page.getByRole("link", { name: /Deployment assistant/ }).click()

  const can = page.getByRole("table", { name: "What this agent can do" })
  await can.getByRole("button", { name: "Grant view on Experiments" }).click()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  await can.getByRole("button", { name: "Show what is inside Experiments" }).click()
  await can.getByRole("link", { name: "storefront" }).click()
  await expect(page.getByText("Deployment assistant").first()).toBeVisible()
})

test("a member or an agent is given access to a single service from its Access tab", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000040/services/00000000-0000-0000-0000-000000000501/permissions")
  await expect(page.getByText(/No one besides owners and admins/)).toBeVisible()

  await page.getByRole("button", { name: "Give access" }).click()
  const dialog = page.getByRole("dialog", { name: "Give access to storefront" })
  await dialog.getByRole("combobox", { name: "Member or agent" }).click()
  await page.getByRole("option", { name: /Deployment assistant/ }).click()
  // view is picked at first: without it they could not see the service.
  await expect(dialog.getByRole("button", { name: "view", pressed: true })).toBeVisible()
  await dialog.getByRole("button", { name: "deploy" }).click()

  const sent: unknown[] = []
  page.on("request", (r) => { if (r.method() === "POST" && r.url().endsWith(`/members/${AGENT}/permissions`)) sent.push(r.postDataJSON()) })
  await dialog.getByRole("button", { name: "Add", exact: true }).click()
  await expect(dialog).toHaveCount(0)
  expect(sent).toEqual([
    { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000501", action: "view" },
    { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000501", action: "deploy" },
  ])
  // A name opens the page where the rest of their access is.
  await expect(page.getByRole("link", { name: "Deployment assistant" })).toHaveAttribute("href", `/agents/${AGENT}`)
})

test("a member's name on an Access tab opens their page", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000003/services/00000000-0000-0000-0000-000000000008/permissions")
  const member = page.getByRole("link", { name: /.+/ }).filter({ has: page.locator(`xpath=self::*[@href="/users/00000000-0000-0000-0000-000000000011"]`) })
  await expect(member).toHaveCount(1)
})

const sentGrants = (page: import("@playwright/test").Page) => {
  const sent: { method: string; body: unknown }[] = []
  page.on("request", (r) => { if (["POST", "DELETE"].includes(r.method()) && /\/members\/[^/]+\/permissions$/.test(r.url())) sent.push({ method: r.method(), body: r.postDataJSON() }) })
  return sent
}

test("a project has an Access tab: who may do what on all of it, saved with Save", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000040/access")
  await page.getByRole("button", { name: "Give access" }).click()
  const dialog = page.getByRole("dialog", { name: "Give access to Experiments" })
  await dialog.getByRole("combobox", { name: "Member or agent" }).click()
  await page.getByRole("option", { name: /Deployment assistant/ }).click()
  await dialog.getByRole("button", { name: "Add", exact: true }).click()
  await expect(page.getByRole("link", { name: "Deployment assistant" })).toBeVisible()

  const sent = sentGrants(page)
  await page.getByRole("button", { name: "Grant deploy to Deployment assistant" }).click()
  expect(sent).toEqual([])
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent).toEqual([{ method: "POST", body: { resource_type: "project", resource_id: "00000000-0000-0000-0000-000000000040", action: "deploy" } }])
})

test("a service's Access tab changes nothing until Save", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000003/services/00000000-0000-0000-0000-000000000006/permissions")
  const sent = sentGrants(page)
  await page.getByRole("button", { name: "Grant create to Deployment assistant" }).click()
  expect(sent).toEqual([])
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent).toEqual([{ method: "POST", body: { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000006", action: "create" } }])
})

test("an agent's page grants on a resource and on a level too", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const can = page.getByRole("table", { name: "What this agent can do" })
  await can.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  await can.getByRole("button", { name: "Show what is in production of Demo Project" }).click()
  const sent = sentGrants(page)
  await can.getByRole("button", { name: "Grant update on web" }).click()
  await can.getByRole("button", { name: "Grant deploy on staging" }).click()
  // What the project gives is shown on each resource, and changed on the project.
  await expect(can.getByRole("row", { name: /web service/ }).getByRole("img", { name: "allowed, from the project" })).toBeVisible()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent).toEqual([
    { method: "POST", body: { resource_type: "project", resource_id: "00000000-0000-0000-0000-0000000000b1", action: "deploy" } },
    { method: "POST", body: { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000007", action: "update" } },
  ])
})

test("a member's page has the same table, without what is an agent's", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/users/00000000-0000-0000-0000-000000000011")
  const can = page.getByRole("table", { name: "What this member can do" })
  await expect(can.getByRole("row", { name: /Demo Project/ })).toBeVisible()
  await expect(page.getByText("Sensitive actions")).toHaveCount(0)
  const sent = sentGrants(page)
  await can.getByRole("button", { name: "Grant view on Experiments" }).click()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent).toEqual([{ method: "POST", body: { resource_type: "project", resource_id: "00000000-0000-0000-0000-000000000040", action: "view" } }])
})

test("the table says a project's row covers all its environments, and a level's only that level", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const can = page.getByRole("table", { name: "What this agent can do" })
  await expect(can.getByRole("row", { name: /Demo Project/ }).getByText("all environments")).toBeVisible()
  // A project with no level has nothing more to say.
  await expect(can.getByRole("row", { name: /Experiments/ }).getByText("all environments")).toHaveCount(0)
  await can.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  await expect(can.getByRole("row", { name: /what is in staging of Demo Project/ }).getByText("this environment only")).toBeVisible()
  await expect(can.getByRole("row", { name: /what is in production of Demo Project/ }).getByText("this environment only")).toBeVisible()
  await expect(page.getByText("A tick on a project counts for everything inside it.")).toBeVisible()
})

test("two projects of the same name are told apart by their slug", async ({ page }) => {
  const project = (n: number, name: string, slug: string) => ({ id: `00000000-0000-0000-0000-0000000000f${n}`, name, slug })
  await answer(page, "GET", "/projects", 200, [project(1, "Shop", "shop"), project(2, "Shop", "shop-2"), project(3, "Blog", "blog-1")])
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const can = page.getByRole("table", { name: "What this agent can do" })
  await expect(can.getByText("shop", { exact: true })).toBeVisible()
  await expect(can.getByText("shop-2", { exact: true })).toBeVisible()
  await expect(can.getByRole("button", { name: "Grant deploy on Shop shop-2" })).toBeVisible()
  // A name of its own is enough.
  await expect(can.getByRole("row", { name: /Blog/ })).toBeVisible()
  await expect(can.getByText("blog-1")).toHaveCount(0)
})

test("ticking a project replaces what was ticked inside it for that action", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const can = page.getByRole("table", { name: "What this agent can do" })
  await can.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  await can.getByRole("button", { name: "Show what is in production of Demo Project" }).click()

  // Ticked on web, then on the whole project, then not: web's is back.
  await can.getByRole("button", { name: "Grant update on web" }).click()
  await can.getByRole("button", { name: "Grant update on Demo Project" }).click()
  await can.getByRole("button", { name: "Revoke update on Demo Project" }).click()
  await can.getByRole("button", { name: "Revoke update on web" }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)

  // api's own deploy, saved, gives way to deploy on the project.
  const sent = sentGrants(page)
  await can.getByRole("button", { name: "Grant deploy on Demo Project" }).click()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent).toEqual([
    { method: "POST", body: { resource_type: "project", resource_id: "00000000-0000-0000-0000-000000000003", action: "deploy" } },
    { method: "DELETE", body: { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000006", action: "deploy" } },
  ])
  // Saved, that was the last of it: nothing comes back.
  await can.getByRole("button", { name: "Revoke deploy on Demo Project" }).click()
  await expect(can.getByRole("button", { name: "Grant deploy on api" })).toBeVisible()
})

test("access given while a change waits for Save is kept by the Save", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000003/services/00000000-0000-0000-0000-000000000006/permissions")
  const sent = sentGrants(page)
  await page.getByRole("button", { name: "Grant create to Deployment assistant" }).click()
  await page.getByRole("button", { name: "Give access" }).click()
  const dialog = page.getByRole("dialog", { name: "Give access to api" })
  await dialog.getByRole("combobox", { name: "Member or agent" }).click()
  await page.getByRole("option", { name: "ravi" }).click()
  await dialog.getByRole("button", { name: "Add", exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent.filter((s) => s.method === "DELETE")).toEqual([])
  await expect(page.getByRole("button", { name: /^Revoke view from ravi$/ })).toBeVisible()
})

const DEMO = "00000000-0000-0000-0000-000000000003"

test("production is given alone, and what is ticked wider or narrower follows", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const can = page.getByRole("table", { name: "What this agent can do" })
  await can.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  await can.getByRole("button", { name: "Show what is in production of Demo Project" }).click()
  const production = can.getByRole("row", { name: /what is in production of Demo Project/ })
  await expect(production.getByRole("img", { name: "allowed, from the project" })).toBeVisible()

  // On production: what is in it follows, staging does not.
  await can.getByRole("button", { name: "Grant update on web" }).click()
  await can.getByRole("button", { name: "Grant update on production of Demo Project" }).click()
  await expect(can.getByRole("row", { name: /web service/ }).getByRole("img", { name: "allowed, from production" })).toBeVisible()
  await expect(can.getByRole("button", { name: "Grant update on staging" })).toBeVisible()
  await expect(can.getByRole("row", { name: /^Hide what is inside Demo Project/ }).getByRole("img", { name: /granted on some of it: production/ })).toBeVisible()

  const sent = sentGrants(page)
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  // web keeps its own: a version before production alone reads only that.
  expect(sent).toEqual([
    { method: "POST", body: { resource_type: "production", resource_id: DEMO, action: "update" } },
    { method: "POST", body: { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000007", action: "update" } },
  ])

  // On the whole project, both give way.
  sent.length = 0
  await can.getByRole("button", { name: "Grant update on Demo Project" }).click()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0)
  expect(sent).toEqual([
    { method: "POST", body: { resource_type: "project", resource_id: DEMO, action: "update" } },
    { method: "DELETE", body: { resource_type: "production", resource_id: DEMO, action: "update" } },
    { method: "DELETE", body: { resource_type: "service", resource_id: "00000000-0000-0000-0000-000000000007", action: "update" } },
  ])
})

test("a project's Access tab gives production alone, apart from all environments", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO}/access`)
  const production = page.getByRole("region", { name: "Production only" })
  await production.getByRole("button", { name: "Give access" }).click()
  const dialog = page.getByRole("dialog", { name: "Give access to production of Demo Project" })
  await expect(dialog.getByText("They get what you pick on production alone")).toBeVisible()
  await dialog.getByRole("combobox", { name: "Member or agent" }).click()
  await page.getByRole("option", { name: "ravi" }).click()
  const sent = sentGrants(page)
  await dialog.getByRole("button", { name: "Add", exact: true }).click()
  await expect(production.getByRole("link", { name: "ravi" })).toBeVisible()
  await expect(page.getByRole("region", { name: "All environments" }).getByRole("link", { name: "ravi" })).toHaveCount(0)
  expect(sent).toEqual([{ method: "POST", body: { resource_type: "production", resource_id: DEMO, action: "view" } }])

  // A project with no level is its production: nothing to tell apart.
  await goto(page, "/projects/00000000-0000-0000-0000-000000000040/access")
  await expect(page.getByRole("button", { name: "Give access" })).toHaveCount(1)
})

test("given production alone, you add to it but are not offered the project's own actions", async ({ page }) => {
  await page.addInitScript((id) => {
    const real = window.fetch
    window.fetch = async (input, init) => {
      const res = await real(input, init)
      if (!String(input instanceof Request ? input.url : input).endsWith(`/projects/${id}`)) return res
      return Response.json({ ...(await res.json()), can: [], can_inside: ["view", "create", "update"] })
    }
  }, DEMO)
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO}/services`)
  await expect(page.getByRole("link", { name: "New resource" }).first()).toBeVisible()
  await expect(page.getByRole("complementary", { name: "Project navigation" }).getByRole("link", { name: "Settings", exact: true })).toHaveCount(0)
  await page.getByRole("button", { name: /^Environment: / }).first().click()
  await expect(page.getByRole("menuitem", { name: "staging" })).toBeVisible()
  await expect(page.getByRole("menuitem", { name: "New level" })).toHaveCount(0)
})

/** Answers the page's requests to method and path itself, from the nth on, in place of the demo. */
const answer = (page: import("@playwright/test").Page, method: string, path: string, status: number, body: unknown, from = 1) =>
  page.addInitScript(([method, path, status, body, from]) => {
    const real = window.fetch
    let seen = 0
    window.fetch = async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input), location.origin)
      if ((init?.method ?? "GET") !== method || !url.pathname.endsWith(path) || ++seen < from) return real(input, init)
      return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } })
    }
  }, [method, path, status, body, from] as const)

test("giving access on a level says it is that level alone", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-0000000000b1/access")
  await page.getByRole("button", { name: "Give access" }).click()
  await expect(page.getByRole("dialog", { name: "Give access to staging of Demo Project" }).getByText("They get what you pick on this level alone, and nothing else in its project.")).toBeVisible()
  await expect(page.getByRole("region", { name: "All environments" })).toHaveCount(0)
})

test("giving up on confirming it's you leaves an agent's access as it was", async ({ page }) => {
  await answer(page, "POST", `/members/${AGENT}/permissions`, 403, { title: "Reauthentication required", detail: "confirm it's you" })
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const sent = sentGrants(page)
  await page.getByRole("button", { name: "Revoke view on Demo Project" }).click()
  await page.getByRole("button", { name: "Grant deploy on Demo Project" }).click()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByRole("button", { name: "Cancel" }).click()
  await expect(page.getByRole("button", { name: "Save", exact: true })).toBeEnabled()
  expect(sent).toEqual([])
})

test("a terminal on a machine asks to confirm it's you, and says so when it was given up", async ({ page }) => {
  await answer(page, "POST", "/terminal/ticket", 403, { title: "Reauthentication required", detail: "confirm it's you" })
  await loginAsDemo(page)
  await goto(page, "/nodes")
  await page.getByRole("link", { name: /worker/ }).first().click()
  await page.getByRole("button", { name: "Terminal", exact: true }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByRole("button", { name: "Cancel" }).click()
  await expect(page.getByText("Could not open the terminal: you did not confirm it's you").first()).toBeVisible()
})

for (const [where, path, on] of [
  ["an agent's page", `/agents/${AGENT}`, "on Demo Project"],
  ["an Access tab", `/projects/${DEMO}/services/00000000-0000-0000-0000-000000000006/permissions`, "Deployment assistant"],
]) {
  test(`a Save that fails half way leaves ${where} showing what was given`, async ({ page }) => {
    await answer(page, "POST", `/members/${AGENT}/permissions`, 500, { detail: "it broke" }, 2)
    await loginAsDemo(page)
    await goto(page, path)
    const cell = (verb: string, action: string) => page.getByRole("button", { name: new RegExp(`^${verb} ${action} .*${on}$`) })
    await cell("Grant", "create").click()
    await cell("Grant", "update").click()
    await page.getByRole("button", { name: "Save", exact: true }).click()
    await expect(page.getByText("Some changes could not be saved.")).toBeVisible()
    await page.getByRole("button", { name: "Reset", exact: true }).click()
    await expect(cell("Revoke", "create")).toBeVisible()
    await expect(cell("Grant", "update")).toBeVisible()
  })
}

test("access that could not be read is an error, not no access", async ({ page }) => {
  await answer(page, "GET", "/permissions", 500, { detail: "it broke" })
  await loginAsDemo(page)
  await goto(page, "/projects/00000000-0000-0000-0000-000000000040/access")
  await expect(page.getByRole("alert")).toHaveText("Could not load who has access: it broke", { timeout: 15_000 })
  await expect(page.getByText("No one besides owners and admins.")).toHaveCount(0)
  await goto(page, `/agents/${AGENT}`)
  await expect(page.getByRole("alert")).toHaveText("Could not load this access: it broke", { timeout: 15_000 })
  await expect(page.getByRole("table", { name: "What this agent can do" })).toHaveCount(0)
})

test("access from another source is shown, and not changed here", async ({ page }) => {
  const via = { kind: "crew", id: "1", label: "crew", name: "Platform" }
  await answer(page, "GET", `/members/${AGENT}/permissions`, 200, [
    { id: "1", resource_type: "project", resource_id: "00000000-0000-0000-0000-0000000000b1", action: "view", via },
  ])
  await answer(page, "GET", `/projects/00000000-0000-0000-0000-0000000000b1/permissions`, 200, [
    { user_id: AGENT, user_name: "Deployment assistant", user_email: "", action: "update", via },
  ])
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  await page.getByRole("button", { name: "Show what is inside Demo Project" }).click()
  await expect(page.getByRole("row", { name: /staging · via crew Platform/ }).getByRole("img", { name: "allowed", exact: true })).toBeVisible()
  // On staging and on what is in it, it is no empty box to tick.
  await page.getByRole("button", { name: "Show what is in staging of Demo Project" }).click()
  await expect(page.getByRole("row", { name: /what is in staging of Demo Project/ }).getByRole("img", { name: "allowed, via crew Platform" })).toBeVisible()
  await expect(page.getByRole("img", { name: "allowed, from the level" }).first()).toBeVisible()
  await goto(page, "/projects/00000000-0000-0000-0000-0000000000b1/access")
  await expect(page.getByTitle("Granted via crew Platform")).toBeVisible()
  await expect(page.getByRole("button", { name: /update .* Deployment assistant/ })).toHaveCount(0)
})

const API = `/projects/${DEMO}/services/00000000-0000-0000-0000-000000000006/permissions`
const RAVI = "00000000-0000-0000-0000-000000000011"

test("a production resource's Access tab lists who has production alone", async ({ page }) => {
  await answer(page, "GET", `/productions/${DEMO}/permissions`, 200, [{ user_id: RAVI, user_name: "ravi", user_email: "ravi@demo.dev", action: "deploy" }])
  await loginAsDemo(page)
  await goto(page, API)
  await expect(page.getByRole("link", { name: "ravi" })).toBeVisible()
  await expect(page.getByTitle("Granted via production")).toHaveText("deploy")
})

test("access another admin gives during a Save is neither lost nor left to save", async ({ page }) => {
  await page.addInitScript(([agent, ravi]) => {
    const real = window.fetch
    window.fetch = async (input, init) => {
      const url = String(input)
      // What this tab reads last comes late: the new list is shown before the Save ends.
      if (url.includes("/mesh/reach")) await new Promise((r) => setTimeout(r, 700))
      const res = await real(input, init)
      if (init?.method === "POST" && url.endsWith(`/members/${agent}/permissions`)) {
        await real(url.replace(agent, ravi), { ...init, body: JSON.stringify({ ...JSON.parse(String(init.body)), action: "delete" }) })
      }
      return res
    }
  }, [AGENT, RAVI])
  await loginAsDemo(page)
  await goto(page, API)
  await page.getByRole("button", { name: "Grant create to Deployment assistant" }).click()
  await page.getByRole("button", { name: "Save", exact: true }).click()
  await expect(page.getByRole("button", { name: "Revoke delete from ravi" })).toBeVisible()
  await expect(page.getByText("Saving changes…")).toHaveCount(0)
  await expect(page.getByText("Unsaved changes")).toHaveCount(0)
})

test("giving access that fails half way still shows what was given", async ({ page }) => {
  await answer(page, "POST", `/members/${RAVI}/permissions`, 500, { detail: "it broke" }, 2)
  await loginAsDemo(page)
  await goto(page, API)
  await page.getByRole("button", { name: "Give access" }).click()
  const dialog = page.getByRole("dialog", { name: "Give access to api" })
  await dialog.getByRole("combobox", { name: "Member or agent" }).click()
  await page.getByRole("option", { name: "ravi" }).click()
  await dialog.getByRole("button", { name: "deploy", exact: true }).click()
  await dialog.getByRole("button", { name: "Add", exact: true }).click()
  await expect(dialog.getByText("it broke")).toBeVisible()
  await expect(dialog.getByRole("combobox", { name: "Member or agent" })).toContainText("ravi")
  await dialog.getByRole("button", { name: "Cancel" }).click()
  await expect(page.getByRole("button", { name: "Revoke view from ravi" })).toBeVisible()
  await expect(page.getByRole("button", { name: "Grant deploy to ravi" })).toBeVisible()
})

test("a rule gives production only, and opens the project's Access tab", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/access")
  await page.getByRole("button", { name: "Add rule" }).click()
  const dialog = page.getByRole("dialog")
  const choose = async (field: string, option: string | RegExp) => {
    await dialog.getByRole("combobox", { name: field }).click()
    await page.getByRole("option", { name: option }).click()
  }
  await choose("Source", /ravi/)
  await choose("Project", "Demo Project")
  await expect(dialog.getByRole("switch", { name: "From their machines" })).toBeVisible()
  await choose("In it", "Production only")
  await expect(dialog.getByRole("switch", { name: "From their machines" })).toHaveCount(0)
  const sent = sentGrants(page)
  await dialog.getByRole("button", { name: "Save rule" }).click()
  await expect(dialog).toHaveCount(0)
  expect(sent).toEqual([{ method: "POST", body: { resource_type: "production", resource_id: DEMO, action: "view" } }])
  await page.getByLabel("Search rules").fill("production of")
  await page.getByRole("link", { name: "Open", exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/projects/${DEMO}/access$`))
})

test("a new key on an agent's page ends in 90 days, or never when chosen", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/agents/${AGENT}`)
  const made = async (name: string, never: boolean) => {
    await page.getByRole("button", { name: "New key" }).first().click()
    const dialog = page.getByRole("dialog", { name: "New key" })
    await dialog.getByRole("textbox").first().fill(name)
    if (never) {
      await dialog.getByRole("combobox", { name: "Expires" }).click()
      await page.getByRole("option", { name: "Never" }).click()
      await expect(dialog.getByText("The key never ends by itself")).toBeVisible()
    }
    const sent = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith(`/agents/${AGENT}/tokens`))
    await dialog.getByRole("button", { name: "Create key" }).click()
    const body = (await sent).postDataJSON()
    await page.keyboard.press("Escape")
    await expect(dialog).toHaveCount(0)
    return body
  }
  expect(Math.round((new Date((await made("ci", false)).expires_at).getTime() - Date.now()) / 864e5)).toBe(90)
  expect((await made("forever", true)).expires_at).toBeUndefined()
})

test.describe("west of Greenwich", () => {
  test.use({ timezoneId: "America/New_York" })
  test("a key ends on the day that was picked", async ({ page }) => {
    await loginAsDemo(page)
    await goto(page, "/connectors")
    await page.getByRole("button", { name: "New key" }).last().click()
    const dialog = page.getByRole("dialog", { name: "New key" })
    await dialog.getByRole("combobox", { name: "Expires" }).click()
    await page.getByRole("option", { name: "Custom date…" }).click()
    await dialog.getByLabel("Expiry date").fill("2030-01-15")
    await expect(dialog.getByText("Ends Jan 15, 2030")).toBeVisible()
  })
})
