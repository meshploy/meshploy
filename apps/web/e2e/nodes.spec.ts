import { test, expect, loginAsDemo, goto } from "./fixtures"

test.describe("Nodes page", () => {
  test.beforeEach(async ({ page }) => {
    await loginAsDemo(page)
  })

  test("nodes page loads and lists mock nodes", async ({ page }) => {
    await goto(page, "/nodes")
    await expect(page.getByText("gateway")).toBeVisible({ timeout: 10_000 })
    await expect(page.getByText("worker-1")).toBeVisible({ timeout: 10_000 })
  })

  test("nodes table lists the gateway, a worker, a mesh-only laptop, a phone and a Mac leaving the mesh", async ({ page }) => {
    await goto(page, "/nodes")
    const rows = page.locator("table tbody tr")
    await expect(rows).toHaveCount(5, { timeout: 10_000 })
    await expect(rows.filter({ hasText: "ravi-laptop" })).toHaveCount(1)
    await expect(rows.filter({ hasText: "ravi-phone" })).toHaveCount(1)
    await expect(rows.filter({ hasText: "ravi-old-mac" })).toHaveCount(1)
  })

  test("node detail page loads", async ({ page }) => {
    await goto(page, "/nodes")
    await page.getByText("gateway").first().click()
    await expect(page.getByText("100.64.0.1")).toBeVisible({ timeout: 10_000 })
  })
})
