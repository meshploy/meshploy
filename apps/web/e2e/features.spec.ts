import { test, expect, loginAsDemo, goto } from "./fixtures"
import { DEMO_PROJECT_ID } from "../src/mocks/data"

// Features: what a workspace turns on, and how the rest of the console
// follows. The demo has both on and in use; ?features=off starts it as a new
// workspace does. A page load starts the demo again, so these click through.
test.describe("Features", () => {
  test.beforeEach(async ({ page }) => {
    await loginAsDemo(page)
  })

  const side = (page: import("@playwright/test").Page, name: string) => page.locator(".global-sidebar").getByRole("link", { name, exact: true })

  test("a new workspace turns runners on, and they join the sidebar", async ({ page }) => {
    await goto(page, "/features?features=off")
    const runners = page.getByRole("switch", { name: "CI runners" })
    await expect(runners).not.toBeChecked({ timeout: 10_000 })
    await expect(page.getByTestId("feature-runners")).toContainText("A GitHub organisation you manage")
    await expect(side(page, "Runners")).toHaveCount(0)
    await runners.click()
    await expect(runners).toBeChecked()
    await expect(side(page, "Runners")).toBeVisible()
  })

  test("a feature in use cannot be turned off, and says what uses it", async ({ page }) => {
    await goto(page, "/features")
    const card = page.getByTestId("feature-previews")
    await expect(card).toContainText("Used by 1 project", { timeout: 10_000 })
    await expect(page.getByRole("switch", { name: "Pull request previews" })).toBeDisabled()
    await expect(page.getByRole("switch", { name: "CI runners" })).toBeDisabled()
    // Freed in the project's settings, it can be.
    await card.getByRole("link", { name: "Demo Project" }).click()
    await page.getByRole("switch", { name: "Preview pull requests" }).click({ timeout: 10_000 })
    await page.getByRole("dialog").getByRole("button", { name: "Turn off" }).click()
    await expect(page.getByRole("dialog")).toHaveCount(0)
    await side(page, "Features").click()
    const previews = page.getByRole("switch", { name: "Pull request previews" })
    await expect(previews).toBeEnabled({ timeout: 10_000 })
    await previews.click()
    await expect(previews).not.toBeChecked()
  })

  test("a feature that is off is nowhere else", async ({ page }) => {
    await goto(page, `/projects/${DEMO_PROJECT_ID}/?features=off`)
    await expect(page.getByRole("heading", { name: "Resources" })).toBeVisible({ timeout: 10_000 })
    await expect(page.getByText("Pull request previews")).toHaveCount(0)
    await goto(page, `/projects/${DEMO_PROJECT_ID}/settings?features=off`)
    await expect(page.getByRole("heading", { name: "Build cache" }).first()).toBeVisible({ timeout: 10_000 })
    await expect(page.getByText("Pull request previews")).toHaveCount(0)
    await goto(page, "/runners?features=off")
    await expect(page.getByText("CI runners are off in this workspace")).toBeVisible({ timeout: 10_000 })
    await page.getByRole("link", { name: "Open Features" }).click()
    await expect(page.getByRole("switch", { name: "CI runners" })).toBeVisible()
  })

  test("a role and a sign-in kept from before do not send an admin away", async ({ page }) => {
    await page.evaluate(() => {
      const edit = (key: string, over: object) => {
        const kept = JSON.parse(localStorage.getItem(key) ?? "{}")
        localStorage.setItem(key, JSON.stringify({ ...kept, state: { ...kept.state, ...over } }))
      }
      edit("meshploy-org", { currentRole: "member" })
      edit("meshploy-auth", { userId: "9f1c2f7e-0000-4000-8000-000000000000" })
    })
    await goto(page, "/features")
    await expect(page.getByRole("switch", { name: "CI runners" })).toBeVisible({ timeout: 10_000 })
    await expect(side(page, "Features")).toBeVisible()
    expect(new URL(page.url()).pathname).toBe("/features")
  })
})
