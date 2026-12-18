import { test, expect, loginAsDemo, goto } from "./fixtures"
import { demoPhone } from "../src/mocks/data"

const KEY = "Y31sIwpBotwFnTgVwXRzcgE7"

// An admin allows a person one phone and sends them a link; the person signs in
// on the phone and confirms. No key is shown on either side.
test.describe("Adding a phone", () => {
  test("an admin allows a person a phone and gets a link and a QR code", async ({ page }) => {
    await loginAsDemo(page)
    await goto(page, "/cluster")
    const group = page.getByRole("radiogroup", { name: "What this node is for" })
    await group.getByRole("radio", { name: /Mesh only/ }).click()
    await page.getByRole("button", { name: "Phone", exact: true }).click()
    await expect(page.getByRole("button", { name: /Generate token|New token/ })).toHaveCount(0)

    const allow = page.getByRole("button", { name: "Allow a phone" })
    await expect(allow).toBeDisabled()
    await page.getByRole("combobox", { name: "Whose phone" }).click()
    await page.getByRole("option").first().click()
    await allow.click()
    await expect(page.getByRole("img", { name: /QR code/ })).toBeVisible()
    await expect(page.getByText(/can add one phone in 24 hours, until/)).toBeVisible()
    await expect(page.getByText(/\/join-phone$/)).toBeVisible()
    await expect(page.getByText(/mprov-/)).toHaveCount(0)

    // The request is out: the button now renews it, for the same person.
    await expect(allow).toHaveCount(0)
    await page.getByRole("button", { name: "Regenerate request" }).click()
    await expect(page.getByRole("img", { name: /QR code/ })).toBeVisible()
  })

  // The answer for one person is never shown under another's name.
  test("changing person while allowing one does not mix them up", async ({ page }) => {
    await loginAsDemo(page)
    await page.evaluate(() => {
      const real = window.fetch
      window.fetch = async (input, init) => {
        const slow = String(input instanceof Request ? input.url : input).endsWith("/phone-allowances")
        if (slow) await new Promise((done) => setTimeout(done, 1500))
        return real(input, init)
      }
    })
    await page.getByRole("link", { name: "Mesh", exact: true }).click()
    await page.getByRole("radio", { name: /Mesh only/ }).click()
    await page.getByRole("button", { name: "Phone", exact: true }).click()
    const pick = page.getByRole("combobox", { name: "Whose phone" })
    await pick.click()
    await page.getByRole("option").first().click()
    await page.getByRole("button", { name: "Allow a phone" }).click()
    await pick.click()
    await page.getByRole("option").nth(1).click()
    await page.waitForTimeout(2000)
    await expect(page.getByText(/can add one phone/)).toHaveCount(0)
    await expect(page.getByRole("button", { name: "Allow a phone" })).toBeEnabled()
  })

  // An agent is a member with no email.
  test("an agent is offered no phone, and removing a phone speaks of a phone", async ({ page }) => {
    await page.addInitScript(() => {
      const real = window.fetch
      window.fetch = async (input, init) => {
        const res = await real(input, init)
        const path = new URL(input instanceof Request ? input.url : String(input), location.origin).pathname
        if (!path.endsWith("/members") || !res.ok) return res
        const data = await res.json()
        data.push({ ...data[0], id: "a", user_id: "a", user_name: "Robot", user_email: "" })
        return new Response(JSON.stringify(data), { status: res.status, headers: { "Content-Type": "application/json" } })
      }
    })
    await loginAsDemo(page)
    await goto(page, "/cluster")
    await page.getByRole("radio", { name: /Mesh only/ }).click()
    await page.getByRole("button", { name: "Phone", exact: true }).click()
    await page.getByRole("combobox", { name: "Whose phone" }).click()
    await expect(page.getByRole("option", { name: "Alex Morgan" })).toBeVisible()
    await expect(page.getByRole("option", { name: "Robot" })).toHaveCount(0)

    await goto(page, `/nodes/${demoPhone.id}`)
    await page.getByRole("button", { name: /^(Remove|Delete)/ }).first().click()
    const dialog = page.getByRole("dialog")
    await expect(dialog.getByText(/The Tailscale app/)).toBeVisible()
    await expect(dialog.getByText(/uninstall|Kubernetes|olumes|cluster/)).toHaveCount(0)
    await dialog.getByRole("button", { name: "Cancel" }).click()
    // Away is an ordinary day for a phone, not a fault.
    await expect(page.getByText("Away", { exact: true })).toBeVisible()
  })

  test("the link explains the steps to someone signed out", async ({ page }) => {
    await goto(page, "/join-phone")
    await expect(page.getByText("https://hs.demo.meshploy.app")).toBeVisible({ timeout: 20_000 })
    await page.getByRole("button", { name: "Android", exact: true }).click()
    await expect(page.getByText(/Use an alternate server/)).toBeVisible()
    await page.getByRole("button", { name: "iPhone", exact: true }).click()
    await expect(page.getByText(/Use custom coordination server/)).toBeVisible()
  })

  // A link with someone else's key must never add their device by itself.
  test("a key asks to sign in, then joins only when confirmed", async ({ page }) => {
    await goto(page, `/join-phone?key=${KEY}`)
    await page.waitForSelector('input[type="email"]', { state: "visible", timeout: 20_000 })
    await page.getByRole("button", { name: "Sign in" }).click()
    await expect(page.getByText(/Add this phone to the network/)).toBeVisible({ timeout: 15_000 })
    expect(page.url()).toContain(`key=${KEY}`)
    await expect(page.getByText("This phone is on the network")).toHaveCount(0)

    await page.getByRole("button", { name: "Add this phone" }).click()
    await expect(page.getByText("This phone is on the network")).toBeVisible()
    await expect(page.getByText("100.64.0.9")).toBeVisible()
  })

  // Signed in as someone the admin did not choose: said before they confirm,
  // with a way to the right account that keeps the phone's key.
  test("a wrong account is told at once, and can be changed", async ({ page }) => {
    await page.addInitScript(() => {
      const real = window.fetch
      window.fetch = (input, init) => {
        const url = String(input instanceof Request ? input.url : input)
        const reply = (body: object) => Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }))
        const second = sessionStorage.getItem("second") === "1"
        if (url.endsWith("/nodes/join-phone") && (init?.method ?? "GET") === "GET") return reply({ allowed: second })
        if (url.endsWith("/api/v1/me")) return reply({ id: "x", username: "x", email: second ? "right@example.com" : "wrong@example.com" })
        return real(input, init)
      }
    })
    await goto(page, `/join-phone?key=${KEY}`)
    await page.waitForSelector('input[type="email"]', { state: "visible", timeout: 20_000 })
    await page.getByRole("button", { name: "Sign in" }).click()
    await expect(page.getByText("No phone is expected for this account")).toBeVisible({ timeout: 15_000 })
    await expect(page.getByText("wrong@example.com")).toBeVisible()
    await expect(page.getByRole("button", { name: "Add this phone" })).toHaveCount(0)

    await page.evaluate(() => sessionStorage.setItem("second", "1"))
    await page.getByRole("button", { name: "Use another account" }).click()
    await page.getByLabel("Email").fill("right@example.com")
    await page.getByRole("button", { name: "Sign in" }).click()
    await expect(page.getByText("right@example.com")).toBeVisible({ timeout: 15_000 })
    await expect(page.getByText("wrong@example.com")).toHaveCount(0)
    expect(page.url()).toContain(`key=${KEY}`)
    await expect(page.getByRole("button", { name: "Add this phone" })).toBeVisible()
    await expect(page.getByRole("button", { name: "Use another account" })).toBeVisible()
  })

  // These screens are used on a phone: nothing runs off the side, what is
  // tapped is big enough for a thumb, and iOS does not zoom into a field.
  for (const width of [320, 412]) {
    test(`fits a ${width}px phone`, async ({ browser }) => {
      const context = await browser.newContext({ viewport: { width, height: 700 }, hasTouch: true, isMobile: true })
      const page = await context.newPage()
      const fits = async () => {
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width)
        for (const el of await page.locator("button:visible, input:visible").all()) {
          const box = (await el.boundingBox())!
          expect(box.height, await el.evaluate((e) => e.outerHTML.slice(0, 120))).toBeGreaterThanOrEqual(44)
        }
      }
      await goto(page, "/join-phone")
      await expect(page.getByRole("button", { name: "Copy address" })).toBeVisible({ timeout: 20_000 })
      await fits()
      await goto(page, `/join-phone?key=${KEY}`)
      const email = page.locator("input#email")
      await email.waitFor({ timeout: 20_000 })
      await fits()
      expect(await email.evaluate((e) => parseFloat(getComputedStyle(e).fontSize))).toBeGreaterThanOrEqual(16)
      await page.getByRole("button", { name: "Sign in" }).click()
      await page.getByRole("button", { name: "Add this phone" }).waitFor({ timeout: 15_000 })
      await fits()
      await context.close()
    })
  }

  // What password managers look for to fill a sign-in form.
  test("the sign-in fields are named for password managers", async ({ page }) => {
    await goto(page, "/login")
    await expect(page.getByLabel("Email")).toHaveAttribute("autocomplete", "username", { timeout: 20_000 })
    await expect(page.locator('input#email[name="email"]')).toBeVisible()
    await expect(page.locator('input#password[name="password"][autocomplete="current-password"]')).toBeVisible()
  })
})
