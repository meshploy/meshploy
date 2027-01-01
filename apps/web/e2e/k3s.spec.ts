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
    await expect(page.getByText("The gateway is about to start the upgrade.")).toBeVisible()
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toHaveCount(0)
    await expect(page.getByText("Upgrading to v1.37.4")).toBeVisible({ timeout: 10_000 })
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toHaveCount(0)
    await expect(machine(page, "worker-1")).toContainText("Updating", { timeout: 10_000 })
    await expect(machine(page, "gateway")).toContainText("Done")
    await expect(machine(page, "gateway")).toContainText("Restart it to finish", { timeout: 15_000 })
    await expect(machine(page, "worker-1")).toContainText("Up to date")
  })

  test("right after an upgrade, the releases from before are not shown as they were", async ({ page }) => {
    await goto(page, "/settings?k3s=checking")
    await expect(page.getByText("Checking every machine after the upgrade.")).toBeVisible({ timeout: 10_000 })
    await expect(machine(page, "gateway")).toContainText("Checking")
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

  test("a machine that did not catch up says why", async ({ page }) => {
    await goto(page, "/settings?k3s=late")
    await expect(machine(page, "worker-1")).toContainText("no space left on device", { timeout: 10_000 })
  })

  test("a patch that did not start at night says why", async ({ page }) => {
    await goto(page, "/settings?k3s=blocked")
    await expect(page.getByText("The last patch did not start that night: Not enough disk")).toBeVisible({ timeout: 10_000 })
  })

  test("an upgrade asks to confirm it's you, and giving up is no error", async ({ page }) => {
    await goto(page, "/settings?k3s=confirm")
    await page.getByRole("button", { name: "Upgrade to v1.37.4" }).click({ timeout: 10_000 })
    const dialog = page.getByRole("dialog")
    await expect(dialog).toBeVisible()
    await dialog.getByRole("button", { name: "Cancel" }).click()
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toBeEnabled()
    await expect(page.getByTestId("k3s-machines")).toBeVisible()
    await expect(page.getByText("Could not reach the server.")).toHaveCount(0)
  })

  test("an upgrade about to start is still so once the page is loaded again", async ({ page }) => {
    await goto(page, "/settings?k3s=starting")
    await page.getByRole("button", { name: "Upgrade to v1.37.4" }).click({ timeout: 10_000 })
    const starting = page.getByText("The gateway is about to start the upgrade.")
    await expect(starting).toBeVisible()
    await expect(page.getByRole("switch", { name: "Take patches at night" })).toBeDisabled()
    await page.reload()
    await expect(starting).toBeVisible({ timeout: 10_000 })
    await expect(page.getByRole("button", { name: "Upgrade to v1.37.4" })).toHaveCount(0)
  })

  test("an upgrade that never started says where to look", async ({ page }) => {
    await goto(page, "/settings?k3s=lost")
    await page.getByRole("button", { name: "Upgrade to v1.37.4" }).click({ timeout: 10_000 })
    await expect(page.getByRole("alert").filter({ hasText: "The upgrade did not start." })).toBeVisible({ timeout: 10_000 })
  })

  test("an upgrade that could not go back says so", async ({ page }) => {
    await goto(page, "/settings?k3s=stuck")
    await expect(page.getByText("not every machine went back to v1.37.3")).toBeVisible({ timeout: 10_000 })
    await expect(machine(page, "gateway")).toContainText("not ready on v1.37.4")
    await expect(page.getByText("sudo meshploy k3s rollback")).toBeVisible()
    await expect(page.getByRole("button", { name: /Try again|Upgrade to/ })).toHaveCount(0)
    await expect(page.getByText("restores the cluster's database")).toHaveCount(0)
  })

  test("changes are refused while the gateway is left on another minor", async ({ page }) => {
    await goto(page, "/settings?k3s=stuck-minor")
    await expect(page.getByText("restores the cluster's database")).toBeVisible({ timeout: 10_000 })
    await expect(page.getByText("Changes are refused until the gateway is back")).toBeVisible()
    await expect(page.getByText("Once the cause is fixed")).toBeVisible()
    await expect(machine(page, "gateway")).toContainText("Did not go back: no space left on device")
  })

  test("with the gateway back nothing more is lost, and the machine that is not back says so", async ({ page }) => {
    await goto(page, "/settings?k3s=stuck-worker")
    await expect(machine(page, "worker-1")).toContainText("Did not go back: no space left on device", { timeout: 10_000 })
    await expect(machine(page, "gateway")).toContainText("Went back")
    await expect(machine(page, "worker-2")).toContainText("not ready on v1.37.4")
    await expect(page.getByText("sudo meshploy k3s rollback")).toBeVisible()
    await expect(page.getByText("restores the cluster's database")).toHaveCount(0)
  })

  test("a release too old for the validated ones is not up to date", async ({ page }) => {
    await goto(page, "/settings?k3s=old")
    await expect(page.getByText("v1.37.3 is too old to be upgraded: the validated releases start at v1.39.1")).toBeVisible({ timeout: 10_000 })
    await expect(machine(page, "gateway")).toContainText("Too old for the validated releases")
  })

  test("the steps of the last upgrade unfold", async ({ page }) => {
    await goto(page, "/settings?k3s=failed")
    const steps = page.getByRole("button", { name: /^Last upgrade/ })
    await expect(steps).toHaveAttribute("aria-expanded", "false", { timeout: 10_000 })
    await steps.click()
    await expect(page.getByText("03:00:47 Updating worker-1")).toBeVisible()
  })

  test("a machine brought to the release alone leaves the others as they are", async ({ page }) => {
    await goto(page, "/settings?k3s=catchup")
    await expect(page.getByText("Bringing worker-1 to v1.37.3")).toBeVisible({ timeout: 10_000 })
    await expect(machine(page, "worker-1")).toContainText("Updating")
    await expect(machine(page, "gateway")).not.toContainText("Updating")
  })

  test("a member reads that one machine moves, not which", async ({ page }) => {
    await goto(page, "/settings?k3s=member-catchup")
    await expect(page.getByText("Bringing a machine to v1.37.3")).toBeVisible({ timeout: 10_000 })
  })

  test("a status that cannot be read says so", async ({ page }) => {
    await goto(page, "/settings?k3s=unread")
    await expect(page.getByText("Which k3s the gateway runs could not be read.")).toBeVisible({ timeout: 20_000 })
  })

  test("a gateway that has not reported says so", async ({ page }) => {
    await goto(page, "/settings?k3s=silent")
    await expect(page.getByText("The gateway has not said yet which k3s it runs.")).toBeVisible({ timeout: 10_000 })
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
    await expect(machine(page, "worker-2")).toContainText("the updater is off")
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
