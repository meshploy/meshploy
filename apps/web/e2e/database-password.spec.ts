import { test, expect, loginAsDemo, goto } from "./fixtures"

const PROJECT = "00000000-0000-0000-0000-000000000003"
const DB = "00000000-0000-0000-0000-000000000008"

// The dialog names what gets the new password and what is left to a person
// before anything changes, and holds a chosen one to what the API accepts.
test("a database's password is changed after saying what it reaches", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, `/projects/${PROJECT}/services/${DB}/overview`)
  await page.getByRole("button", { name: "Change password" }).click()
  const dialog = page.getByRole("dialog")
  await expect(dialog.getByTestId("password-updated")).toContainText("nightly-report")
  await expect(dialog.getByTestId("password-by-hand")).toContainText("Git")

  await dialog.getByRole("button", { name: "Choose my own" }).click()
  const go = dialog.getByRole("button", { name: "Change password and restart" })
  await expect(go).toBeDisabled()
  await dialog.getByLabel("New password").fill("p@ss word!!!!!")
  await expect(go).toBeDisabled()
  await dialog.getByLabel("New password").fill("a-Better_one.2027")
  await go.click()
  await expect(dialog).toContainText("has a new password")
  await dialog.getByRole("button", { name: "Done" }).click()
  await page.getByRole("button", { name: "Show Password" }).click()
  await expect(page.getByText("a-Better_one.2027", { exact: true })).toBeVisible()
})
