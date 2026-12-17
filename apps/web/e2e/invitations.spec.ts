import { test, expect, loginAsDemo, goto } from "./fixtures"

test("without email set up, an invitation is a link to copy", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/users")
  await page.getByRole("button", { name: "Invite" }).first().click()
  await page.getByPlaceholder("person@example.com").fill("ada@example.com")
  await page.getByRole("button", { name: "Generate link" }).click()
  await expect(page.getByRole("dialog")).toContainText("/register?token=")
  await page.getByRole("button", { name: "Done" }).click()
  const row = page.getByRole("row", { name: /ada@example.com/ })
  await expect(row).toContainText("Invite pending")
  await expect(row.getByRole("button", { name: "Copy link" })).toBeVisible()
})

test("with email set up, an invitation is emailed and its link is not shown", async ({ page }) => {
  await loginAsDemo(page)
  // The demo keeps its settings in the page, so from here on by links alone.
  await page.evaluate(async () => {
    const org = JSON.parse(localStorage.getItem("meshploy-org") ?? "{}").state?.currentOrg?.id
    await fetch(`/api/v1/orgs/${org}/email-config`, { method: "PUT", body: JSON.stringify({ host: "smtp.example.com", port: 587, from_address: "hello@example.com" }) })
  })
  await page.getByRole("link", { name: "Users", exact: true }).click()
  await page.getByRole("button", { name: "Invite" }).first().click()
  await page.getByPlaceholder("person@example.com").fill("ada@example.com")
  await page.getByRole("button", { name: "Send invitation" }).click()
  const dialog = page.getByRole("dialog")
  await expect(dialog).toContainText("We emailed ada@example.com a link to join")
  await expect(dialog).not.toContainText("/register")
  await page.getByRole("button", { name: "Done" }).click()
  const row = page.getByRole("row", { name: /ada@example.com/ })
  await expect(row).toContainText("Invited by email")
  await expect(row.getByRole("button", { name: "Copy link" })).toHaveCount(0)
  await row.getByRole("button", { name: "Send again" }).click()
  await expect(row.getByRole("button", { name: "Sent" })).toBeVisible()
})
