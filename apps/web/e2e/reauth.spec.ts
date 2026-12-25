import type { Page } from "@playwright/test"
import { test, expect, loginAsDemo, goto } from "./fixtures"

// Inviting an admin, which asks to confirm until the person has.
async function inviteAnAdmin(page: Page, totp = false) {
  await page.addInitScript((totp) => {
    const real = window.fetch
    let confirmed = false
    window.fetch = async (input, init) => {
      if (String(input).endsWith("/api/v1/me")) return Response.json({ ...(await (await real(input, init)).json()), totp_enabled: totp })
      if (String(input).endsWith("/me/reauth")) {
        const { password, code } = JSON.parse(String(init?.body))
        confirmed = totp ? code === "123456" : password === "secret"
        if (!confirmed) return Response.json({ detail: "that is not right" }, { status: 422 })
      }
      if (init?.method === "POST" && String(input).endsWith("/invitations") && !confirmed)
        return Response.json({ title: "Reauthentication required", detail: "confirm it's you" }, { status: 403 })
      return real(input, init)
    }
  }, totp)
  await loginAsDemo(page)
  await goto(page, "/users")
  await page.getByRole("button", { name: "Invite" }).first().click()
  await page.getByPlaceholder("person@example.com").fill("ada@example.com")
  await page.getByRole("button", { name: "Generate link" }).click()
  await expect(page.getByRole("dialog", { name: "Confirm it's you" })).toBeVisible()
}

test("an action that asks to confirm goes through once confirmed", async ({ page }) => {
  await inviteAnAdmin(page)
  await page.getByRole("textbox", { name: "Password" }).fill("secret")
  await page.getByRole("button", { name: "Confirm" }).click()
  await expect(page.getByRole("dialog").filter({ hasText: "/register?token=" })).toBeVisible()
})

for (const giveUp of ["Cancel", "Escape"]) {
  test(`${giveUp} gives up the confirmation, not the form it came from`, async ({ page }) => {
    await inviteAnAdmin(page)
    const confirm = page.getByRole("dialog", { name: "Confirm it's you" })
    if (giveUp === "Cancel") await confirm.getByRole("button", { name: "Cancel" }).click()
    else await page.keyboard.press("Escape")
    await expect(confirm).toBeHidden()
    await expect(page.getByPlaceholder("person@example.com")).toHaveValue("ada@example.com")
    await expect(page.getByRole("alert")).toHaveCount(0)
  })
}

test("with two-factor it takes a code, and says when one is wrong", async ({ page }) => {
  await inviteAnAdmin(page, true)
  const confirm = page.getByRole("dialog", { name: "Confirm it's you" })
  await expect(confirm.getByRole("textbox", { name: "Password" })).toHaveCount(0)
  await confirm.getByLabel("Code from your authenticator app").fill("000000")
  await confirm.getByRole("button", { name: "Confirm" }).click()
  await expect(confirm.getByRole("alert")).toHaveText("that is not right")
  await confirm.getByLabel("Code from your authenticator app").fill("123456")
  await confirm.getByRole("button", { name: "Confirm" }).click()
  await expect(page.getByRole("dialog").filter({ hasText: "/register?token=" })).toBeVisible()
})

const PROJECT = "/projects/00000000-0000-0000-0000-000000000003"

test("giving up on a write leaves the explorer's results as they were", async ({ page }) => {
  await page.addInitScript(() => {
    const real = window.fetch
    window.fetch = async (input, init) =>
      String(input).endsWith("/db/query") && !JSON.parse(String(init?.body)).read_only
        ? Response.json({ title: "Reauthentication required", detail: "confirm it's you" }, { status: 403 })
        : real(input, init)
  })
  await loginAsDemo(page)
  await goto(page, `${PROJECT}/services/00000000-0000-0000-0000-000000000008/overview`)
  await page.getByRole("button", { name: "Open Explorer" }).click()
  await page.getByPlaceholder("SELECT * FROM ...").fill("SELECT * FROM users")
  await page.getByRole("button", { name: "Run", exact: true }).click()
  await expect(page.getByText("alex@example.com")).toBeVisible()
  await page.getByLabel("Read-only").uncheck()
  await page.getByRole("button", { name: "Run", exact: true }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByRole("button", { name: "Cancel" }).click()
  await expect(page.getByRole("dialog")).toHaveCount(0)
  await expect(page.getByText("alex@example.com")).toBeVisible()
})

test("giving up on destroying a stack hides no later error", async ({ page }) => {
  await page.addInitScript(() => {
    const real = window.fetch
    window.fetch = async (input, init) => {
      if (String(input).endsWith("/destroy"))
        return Response.json({ title: "Reauthentication required", detail: "confirm it's you" }, { status: 403 })
      if (String(input).endsWith("/sync")) return Response.json({ warning: "Mounts files of the repository", suggested_mode: "file" })
      if (init?.method === "PUT" && String(input).includes("/stacks/")) return Response.json({ detail: "the stack is busy" }, { status: 409 })
      return real(input, init)
    }
  })
  await loginAsDemo(page)
  await goto(page, `${PROJECT}/stacks/00000000-0000-0000-0000-0000000000c2/editor`)
  await page.getByRole("button", { name: "Sync" }).click()
  await page.getByRole("button", { name: "Destroy" }).click()
  await page.getByRole("dialog", { name: "Destroy this stack?" }).getByRole("button", { name: "Destroy" }).click()
  await page.getByRole("dialog", { name: "Confirm it's you" }).getByRole("button", { name: "Cancel" }).click()
  await page.getByRole("dialog", { name: "Destroy this stack?" }).getByRole("button", { name: "Cancel" }).click()
  await page.getByRole("button", { name: "Switch to file only" }).click()
  await expect(page.getByRole("alert")).toHaveText("the stack is busy")
})

test("connecting an application as an admin agent asks to confirm, on its own page", async ({ page }) => {
  await page.addInitScript(() => {
    const real = window.fetch
    let confirmed = false
    window.fetch = async (input, init) => {
      if (String(input).endsWith("/me/reauth")) confirmed = true
      if (init?.method === "POST" && String(input).endsWith("/oauth/authorize") && !confirmed)
        return Response.json({ title: "Reauthentication required", detail: "confirm it's you" }, { status: 403 })
      return real(input, init)
    }
  })
  await loginAsDemo(page)
  await goto(page, "/oauth/authorize?response_type=code&client_id=c&redirect_uri=http://127.0.0.1/cb&code_challenge=x&code_challenge_method=S256")
  const confirm = page.getByRole("dialog", { name: "Confirm it's you" })
  await page.getByRole("button", { name: "Allow" }).click()
  await confirm.getByRole("button", { name: "Cancel" }).click()
  await expect(confirm).toBeHidden()
  await expect(page.getByRole("alert")).toHaveCount(0)
  await page.getByRole("button", { name: "Allow" }).click()
  await confirm.getByRole("textbox", { name: "Password" }).fill("secret")
  await confirm.getByRole("button", { name: "Confirm" }).click()
  await expect(page).not.toHaveURL(/oauth\/authorize/)
})
