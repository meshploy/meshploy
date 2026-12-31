import { test, expect, loginAsDemo, goto } from "./fixtures"
import { DEMO_ORG_ID, DEMO_PROJECT_ID, DEMO_SVC_API } from "../src/mocks/data"

// A build that found no start command and a FastAPI app loading torch leaves
// advice on the overview; following it opens the service with each fix, and
// taking one saves it and offers the redeploy that applies it.
test("advice from a build leads from the overview to its fix", async ({ page }) => {
  test.setTimeout(60_000)
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/services`)
  await page.evaluate(async ([org, project, svc]) => {
    await fetch(`/api/v1/orgs/${org}/projects/${project}/services/${svc}/__stack`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ languages: ["python"], framework: "fastapi", entry: "app.main:app", heavy: ["torch"], no_start_command: true, dockerfile: "Dockerfile", dockerfile_cmd: true }),
    })
  }, [DEMO_ORG_ID, DEMO_PROJECT_ID, DEMO_SVC_API])

  // Client-side navigation keeps the demo's state.
  await page.getByRole("link", { name: "Overview" }).first().click()
  const attention = page.getByRole("region", { name: /Needs attention/ })
  await expect(attention).toContainText("api: no start command and likely to need more memory", { timeout: 15_000 })
  await attention.getByRole("link", { name: /api: no start command/ }).click()

  const panel = page.getByTestId("hints-panel")
  // The page may have read the hints just before: it reads them again 15 s later.
  await expect(panel.getByTestId("hint-start_command")).toContainText("It looks like a FastAPI app in app/main.py", { timeout: 30_000 })
  await expect(panel.getByRole("button", { name: "Build with its Dockerfile" })).toBeVisible()

  // The start command opens prefilled, to be checked before it is saved.
  await panel.getByRole("button", { name: "Set start command" }).click()
  await expect(panel.getByRole("textbox", { name: "Start command" })).toHaveValue("uvicorn app.main:app --host 0.0.0.0 --port $PORT")
  await panel.getByRole("button", { name: "Save" }).click()
  await expect(panel.getByTestId("hint-start_command")).toHaveCount(0, { timeout: 15_000 })
  await expect(panel.getByRole("status")).toContainText("Saved")
  await expect(panel.getByRole("button", { name: "Redeploy now" })).toBeVisible()

  // Memory: one click.
  await panel.getByRole("button", { name: "Set limit to 2 GiB" }).click()
  await expect(panel.getByTestId("hint-memory")).toHaveCount(0, { timeout: 15_000 })
})

// Dismissing sets the advice aside.
test("a hint can be dismissed", async ({ page }) => {
  test.setTimeout(60_000)
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/services`)
  await page.evaluate(async ([org, project, svc]) => {
    await fetch(`/api/v1/orgs/${org}/projects/${project}/services/${svc}/__stack`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ heavy: ["puppeteer"] }),
    })
  }, [DEMO_ORG_ID, DEMO_PROJECT_ID, DEMO_SVC_API])
  await page.getByRole("link", { name: /^api port/ }).click()
  const hint = page.getByTestId("hint-memory")
  // Read again 15 s later, as above.
  await expect(hint).toContainText("It depends on puppeteer, which usually needs 1 GiB or more; its memory limit is 512 MiB.", { timeout: 30_000 })
  await hint.getByRole("button", { name: /Dismiss/ }).click()
  await expect(hint).toHaveCount(0, { timeout: 15_000 })
})

// A hole in the app's image is told apart from advice: it is named on the
// overview, says what to do on the service, and has no dismiss.
test("a security hole in an app's image is named until it is updated", async ({ page }) => {
  test.setTimeout(60_000)
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/services`)
  await page.evaluate(async ([org, project, svc]) => {
    await fetch(`/api/v1/orgs/${org}/projects/${project}/services/${svc}/__stack`, {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ security: { severity: "critical", title: "Adminer 5.5.1 has a security hole", link: "https://example.com/hole",
        detail: "Anyone who can open its sign-in page can run code on the server. It runs 5.5.1, and 6.3.4 closes the hole." } }),
    })
  }, [DEMO_ORG_ID, DEMO_PROJECT_ID, DEMO_SVC_API])
  await page.getByRole("link", { name: "Overview" }).first().click()
  const attention = page.getByRole("region", { name: /Needs attention/ })
  await attention.getByRole("link", { name: /Adminer 5\.5\.1 has a security hole/ }).click({ timeout: 15_000 })
  const hole = page.getByTestId("hint-security")
  await expect(hole).toContainText("6.3.4 closes the hole", { timeout: 30_000 })
  await expect(hole.getByRole("link", { name: "About this hole" })).toHaveAttribute("href", "https://example.com/hole")
  await expect(hole.getByRole("button")).toHaveCount(0)
  await expect(page.getByTestId("hints-panel")).toHaveCount(0)
})
