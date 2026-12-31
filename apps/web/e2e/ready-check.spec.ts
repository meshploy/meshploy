import { test, expect, loginAsDemo, goto } from "./fixtures"
import { DEMO_PROJECT_ID, DEMO_SVC_API } from "../src/mocks/data"

test("a ready check is set, kept and turned off", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/projects/${DEMO_PROJECT_ID}/services/${DEMO_SVC_API}/config`)
  const toggle = page.getByRole("switch", { name: "Ready check" })
  const save = page.getByRole("region", { name: "Unsaved configuration changes" }).getByRole("button", { name: "Save" })
  await toggle.click()
  const check = page.getByTestId("ready-check")
  await check.getByLabel("Path", { exact: true }).fill("ready")
  await expect(check).toContainText("Start it with a slash")
  await check.getByLabel("Path", { exact: true }).fill("/healthy")
  await check.getByLabel("May take up to (seconds)").fill("300")
  await save.click()
  await expect(save).toBeHidden()

  await page.getByRole("link", { name: "Overview", exact: true }).last().click()
  await page.getByRole("link", { name: "Configuration", exact: true }).click()
  await expect(check.getByLabel("Path", { exact: true })).toHaveValue("/healthy")
  await expect(check.getByLabel("May take up to (seconds)")).toHaveValue("300")
  await toggle.click()
  await save.click()
  await expect(save).toBeHidden()
  await expect(check).toBeHidden()
})
