import { test, expect, loginAsDemo, goto, DEMO_EMAIL } from "./fixtures"

test.describe("Demo auth", () => {
  test("login form is pre-filled with demo credentials", async ({ page }) => {
    await goto(page, "/login")
    await expect(page.locator('input[type="email"]')).toHaveValue(DEMO_EMAIL)
    await expect(page.locator('input[type="password"]')).toHaveValue("demo")
  })

  test("login succeeds and redirects to dashboard", async ({ page }) => {
    await loginAsDemo(page)
    await expect(page).not.toHaveURL(/login/)
  })

  test("authenticated app layout renders after login", async ({ page }) => {
    await loginAsDemo(page)
    // Sidebar nav contains the main app navigation links
    await expect(page.getByRole("navigation").first()).toBeVisible({ timeout: 10_000 })
  })

  test("two-factor setup asks for the password first", async ({ page }) => {
    await loginAsDemo(page)
    await goto(page, "/account")
    await page.getByRole("button", { name: "Enable 2FA" }).click()
    await expect(page.getByRole("button", { name: "Continue" })).toBeDisabled()
    await page.getByLabel("Confirm your password").fill("demo")
    const setup = page.waitForRequest("**/api/v1/me/totp/setup")
    await page.getByRole("button", { name: "Continue" }).click()
    expect((await setup).postDataJSON()).toEqual({ password: "demo" })
    await page.getByPlaceholder("000000").fill("123456")
    await page.getByRole("button", { name: "Verify & Enable" }).click()
    await page.getByRole("button", { name: "Done" }).click()

    // Both ways of forgetting trusted devices say a code will be asked for.
    await expect(page.locator("#account-password")).toContainText("Your trusted devices will ask for a two-factor code again")
    await page.getByRole("button", { name: "Forget trusted devices" }).click()
    await expect(page.locator("#account-security")).toContainText("Every device you trusted will ask for a two-factor code")
    await page.getByRole("button", { name: "Forget devices" }).click()
    await page.getByRole("button", { name: "Disable" }).click()
    const code = page.getByLabel("Authenticator or recovery code")
    await code.fill("123 456")
    await expect(code).toHaveValue("123456")
    await code.fill("aaaaa-bbbbb-ccccc-ddddd")
    await page.getByRole("button", { name: "Confirm Disable" }).click()
    await expect(page.getByRole("button", { name: "Enable 2FA" })).toBeVisible()
  })

  test("the owner resets a member's two-factor with their own password and code", async ({ page }) => {
    await loginAsDemo(page)
    await goto(page, "/users")
    await page.getByRole("link", { name: "Permissions for ravi" }).click()
    // Not before the owner uses two-factor too.
    const reset = page.getByRole("button", { name: "Reset", exact: true })
    await expect(reset).toBeDisabled()
    await page.getByRole("link", { name: "your Account page" }).click()
    await page.getByRole("button", { name: "Enable 2FA" }).click()
    await page.getByLabel("Confirm your password").fill("demo")
    await page.getByRole("button", { name: "Continue" }).click()
    await page.getByPlaceholder("000000").fill("123456")
    await page.getByRole("button", { name: "Verify & Enable" }).click()
    await page.getByRole("button", { name: "Done" }).click()

    // By links: a reload would forget it in the demo.
    await page.getByRole("link", { name: "Users", exact: true }).click()
    await page.getByRole("link", { name: "Permissions for ravi" }).click()
    await reset.click()
    const confirm = page.getByRole("button", { name: "Reset two-factor" })
    await expect(confirm).toBeDisabled()
    await page.getByLabel("Your own password").fill("demo")
    await expect(confirm).toBeDisabled()
    await page.getByLabel("Your own two-factor code").fill("123 456")
    const sent = page.waitForRequest("**/reset-totp")
    await confirm.click()
    expect((await sent).postDataJSON()).toEqual({ password: "demo", code: "123456" })
    await expect(page.getByRole("dialog")).toBeHidden()
    await expect(reset).toBeHidden()
  })

  for (const trust of [false, true]) {
    test(`signing in with a code ${trust ? "trusts the device when asked" : "does not trust the device by itself"}`, async ({ page }) => {
      await goto(page, "/login")
      await page.locator('input[type="email"]').fill("2fa@meshploy.com")
      await page.getByRole("button", { name: "Sign in" }).click()
      const box = page.getByLabel("Trust this device for 30 days")
      await expect(box).not.toBeChecked()
      if (trust) await box.check()
      await page.getByPlaceholder("000000").fill("123456")
      const sent = page.waitForRequest("**/api/v1/auth/totp")
      await page.getByRole("button", { name: "Verify" }).click()
      expect((await sent).postDataJSON()).toEqual({ mfa_token: "demo-mfa", code: "123456", trust_device: trust })
      await page.waitForURL((url) => !url.pathname.includes("/login"))
    })
  }

  test("the test email is offered to the person's own address", async ({ page }) => {
    await loginAsDemo(page)
    await goto(page, "/integrations/new?category=email")
    await page.getByPlaceholder("smtp.example.com").fill("smtp.example.test")
    await page.locator('input[autocomplete="new-password"]').fill("secret")
    await page.getByPlaceholder("noreply@yourcompany.com").fill("noreply@example.test")
    await page.getByRole("button", { name: "Save provider" }).click()
    await page.getByRole("button", { name: "Test", exact: true }).click()
    await expect(page.getByRole("dialog").getByRole("textbox")).toHaveValue(DEMO_EMAIL)
  })
})
