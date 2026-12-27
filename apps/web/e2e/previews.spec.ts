import { test, expect, loginAsDemo, goto } from "./fixtures"
import { DEMO_PROJECT_ID } from "../src/mocks/data"

// Pull request previews: the list on the project's overview, a preview's own
// pages, and the setting. The demo has one preview in every state.
test.describe("Pull request previews", () => {
  test.beforeEach(async ({ page }) => {
    await loginAsDemo(page)
  })

  const row = (page: import("@playwright/test").Page, text: string) => page.getByTestId("preview-row").filter({ hasText: text })

  test("each open pull request says where it stands", async ({ page }) => {
    await goto(page, `/projects/${DEMO_PROJECT_ID}/`)
    await expect(row(page, "#131")).toContainText("Building", { timeout: 10_000 })
    await expect(row(page, "#128")).toContainText("Live")
    await expect(row(page, "#128").getByRole("link", { name: /^Open shop-pr-128/ })).toBeVisible()
    await expect(row(page, "#126")).toContainText("does not use production's database")
    await expect(row(page, "#124").getByRole("link", { name: "See why web failed" })).toBeVisible()
    await expect(row(page, "#122")).toContainText("starts when another closes")
    await expect(row(page, "#109")).toContainText("The next push starts it again")
  })

  test("a preview is a place of its own, and no level", async ({ page }) => {
    await goto(page, `/projects/${DEMO_PROJECT_ID}/`)
    await page.getByRole("button", { name: "Actions for pull request 128" }).click({ timeout: 10_000 })
    await page.getByRole("menuitem", { name: "Services and logs" }).click()
    await expect(page.getByRole("status").filter({ hasText: "You are in pr-128" })).toBeVisible()
    const switcher = page.getByRole("button", { name: "Preview: pr-128" })
    await switcher.click()
    await expect(page.getByRole("menuitem", { name: /staging/ })).toBeVisible()
    await expect(page.getByRole("menuitem", { name: /pr-/ })).toHaveCount(0)
    await expect(page.getByRole("menuitem", { name: "New level" })).toHaveCount(0)
    await page.keyboard.press("Escape")
    await page.getByRole("link", { name: "Back to the project" }).click()
    await expect(page.getByRole("heading", { name: "Project overview" })).toBeVisible()
  })

  test("deleting one asks first and leaves the pull request listed", async ({ page }) => {
    await goto(page, `/projects/${DEMO_PROJECT_ID}/`)
    await page.getByRole("button", { name: "Actions for pull request 128" }).click({ timeout: 10_000 })
    await page.getByRole("menuitem", { name: "Delete preview" }).click()
    await page.getByRole("dialog").getByRole("button", { name: "Delete preview" }).click()
    await expect(row(page, "#128")).toContainText("Deleted")
  })

  test("the comment on the pull request is on until switched off", async ({ page }) => {
    await goto(page, `/projects/${DEMO_PROJECT_ID}/settings`)
    const comments = page.getByRole("switch", { name: "Comment on the pull request" })
    await expect(comments).toBeChecked({ timeout: 10_000 })
    const saved = page.waitForRequest((r) => r.method() === "PUT" && r.url().endsWith("/preview-settings"))
    await comments.click()
    expect((await saved).postDataJSON()).toMatchObject({ comments_off: true, idle_days: 7 })
    await expect(comments).not.toBeChecked()
  })

  test("a refused comment says what its provider needs", async ({ page }) => {
    await page.addInitScript(() => {
      const real = window.fetch
      window.fetch = async (...args) => {
        const res = await real(...args)
        const by = sessionStorage.getItem("refused-by")
        if (!by || !res.url.endsWith("/preview-settings")) return res
        const body = await res.json()
        Object.assign(body.settings, { comments_refused: "acme", comments_refused_by: by })
        return new Response(JSON.stringify(body), { status: res.status, headers: { "content-type": "application/json" } })
      }
    })
    for (const [provider, needs] of [["gitlab", "needs the api scope"], ["gitea", "needs write access to issue"], ["github", "set Pull requests to Read and write"]]) {
      await page.evaluate((v) => sessionStorage.setItem("refused-by", v), provider)
      await page.goto(`/projects/${DEMO_PROJECT_ID}/settings`)
      await expect(page.getByText(needs)).toBeVisible({ timeout: 10_000 })
    }
  })

  test("production's data is asked about, and turning off then on works", async ({ page }) => {
    await goto(page, `/projects/${DEMO_PROJECT_ID}/settings`)
    const dialog = page.getByRole("dialog")
    await page.getByRole("switch", { name: "Let previews use production's databases" }).click({ timeout: 10_000 })
    await expect(dialog).toContainText("read and write production's databases")
    await dialog.getByRole("button", { name: "Cancel" }).click()
    const main = page.getByRole("switch", { name: "Preview pull requests" })
    await main.click()
    await expect(dialog).toContainText("4 running previews")
    await dialog.getByRole("button", { name: "Turn off" }).click()
    await expect(main).not.toBeChecked()
    await main.click()
    await expect(dialog).toContainText("never production's")
    await dialog.getByRole("button", { name: "Turn on" }).click()
    await expect(main).toBeChecked()
  })
})

test("deleting a preview from inside it goes back to the project", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/`)
  await page.getByRole("button", { name: "Actions for pull request 128" }).click({ timeout: 10_000 })
  await page.getByRole("menuitem", { name: "Services and logs" }).click()
  await expect(page.getByRole("heading", { name: "Pull request preview" })).toBeInViewport()
  await page.getByRole("button", { name: "Actions for pull request 128" }).click()
  await page.getByRole("menuitem", { name: "Delete preview" }).click()
  await page.getByRole("dialog").getByRole("button", { name: "Delete preview" }).click()
  await expect(page.getByRole("heading", { name: "Project overview" })).toBeVisible()
  await expect(page.getByTestId("preview-row").filter({ hasText: "#128" })).toContainText("Deleted")
})

test("off, the project offers to set previews up, at their settings", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/settings`)
  await page.getByRole("switch", { name: "Preview pull requests" }).click({ timeout: 10_000 })
  await page.getByRole("dialog").getByRole("button", { name: "Turn off" }).click()
  await page.getByRole("complementary", { name: "Project navigation" }).getByRole("link", { name: "Overview", exact: true }).click()
  await page.getByRole("link", { name: "Set up previews" }).click()
  await expect(page.locator("#project-previews")).toBeInViewport()
})

test("checking now ends when the check has been made", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/`)
  await page.getByRole("button", { name: "Check now" }).click({ timeout: 10_000 })
  await expect(page.getByRole("button", { name: "Check now" })).toBeEnabled()
})
