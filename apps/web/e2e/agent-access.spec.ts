import { test, expect, loginAsDemo, goto } from "./fixtures"

const AGENT = "00000000-0000-0000-0000-000000000044"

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
