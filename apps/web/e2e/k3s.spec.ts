import { test, expect, loginAsDemo, goto } from "./fixtures"

// The cluster's k3s in Settings, machine by machine. ?k3s= picks where the
// demo's cluster stands (src/mocks/handlers/k3s.ts).
test.describe("k3s upgrades", () => {
  test.beforeEach(async ({ page }) => {
    await loginAsDemo(page)
  })

  const machine = (page: import("@playwright/test").Page, name: string) => page.getByTestId("k3s-machines").getByRole("row", { name })

  test("an upgrade is followed on each machine, and says what is left to do", async ({ page }) => {
    await goto(page, "/settings")
    await expect(machine(page, "gateway")).toContainText("Goes first", { timeout: 10_000 })
    await expect(machine(page, "worker-2")).toContainText("Off: updated when it is back")
    await page.getByRole("button", { name: "Upgrade to v1.37.4" }).click()
    await expect(page.getByText("Upgrading to v1.37.4")).toBeVisible()
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toHaveCount(0)
    await expect(machine(page, "worker-1")).toContainText("Updating", { timeout: 10_000 })
    await expect(machine(page, "gateway")).toContainText("Done")
    await expect(machine(page, "gateway")).toContainText("Restart it to finish", { timeout: 15_000 })
    await expect(machine(page, "worker-1")).toContainText("Up to date")
  })

  test("a failed upgrade says which machine, and can be tried again", async ({ page }) => {
    await goto(page, "/settings?k3s=failed")
    await expect(page.getByText("everything is back on v1.37.3")).toBeVisible({ timeout: 10_000 })
    await expect(machine(page, "worker-1")).toContainText("not ready on v1.37.4")
    await expect(machine(page, "gateway")).toContainText("Went back")
    await expect(page.getByRole("button", { name: "Try again" })).toBeEnabled()
  })

  test("what blocks an upgrade is said", async ({ page }) => {
    await goto(page, "/settings?k3s=refused")
    await page.getByRole("button", { name: "Upgrade to v1.37.4" }).click({ timeout: 10_000 })
    await expect(page.getByRole("alert").filter({ hasText: "A build is running." })).toBeVisible({ timeout: 10_000 })
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toBeEnabled()
  })

  test("patches at night are off until turned on, at the hour chosen", async ({ page }) => {
    await goto(page, "/settings")
    const night = page.getByRole("switch", { name: "Take patches at night" })
    await expect(night).not.toBeChecked({ timeout: 10_000 })
    await night.click()
    await expect(night).toBeChecked()
    const hour = page.getByRole("combobox", { name: "Hour, on the server's clock" })
    await expect(hour).toContainText("03:00")
    await hour.click()
    await page.getByRole("option", { name: "05:00" }).click()
    await expect(hour).toContainText("05:00")
    await expect(night).toBeChecked()
  })

  test("with the updater off nothing can be asked, and it says how to turn it on", async ({ page }) => {
    await goto(page, "/settings?k3s=off")
    await expect(page.getByText("sudo meshploy updater start")).toBeVisible({ timeout: 10_000 })
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toBeDisabled()
    await expect(page.getByRole("switch", { name: "Take patches at night" })).toBeDisabled()
  })

  test("a member reads the release, not the machines nor the controls", async ({ page }) => {
    await goto(page, "/settings?k3s=member")
    await expect(page.getByText("v1.37.4 is ready, you run v1.37.3")).toBeVisible({ timeout: 10_000 })
    await expect(page.getByTestId("k3s-machines")).toHaveCount(0)
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toHaveCount(0)
    await expect(page.getByRole("switch", { name: "Take patches at night" })).toHaveCount(0)
  })
})
