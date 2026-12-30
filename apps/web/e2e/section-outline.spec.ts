import { test, expect, loginAsDemo, goto } from "./fixtures"

// Only the page's own panel may scroll: the frames around it cannot be scrolled
// back by hand, so one that moves leaves the console stuck out of place.
test("a section picked in the settings outline scrolls the page alone", async ({ page }) => {
  await loginAsDemo(page)
  await goto(page, "/settings?owner")
  await expect(page.getByRole("textbox", { name: "Link token" })).toBeAttached()
  await page.getByRole("navigation", { name: "On this page" }).getByRole("link", { name: "Licence", exact: true }).click()
  await expect(page.locator("#licence")).toBeInViewport()
  await page.waitForTimeout(500) // the end of the smooth scroll
  expect(await page.locator(".console-route").evaluate((el) => el.scrollTop)).toBeGreaterThan(200)
  expect(await page.evaluate(() => [...document.querySelectorAll("*")]
    .filter((el) => el.scrollTop > 0 && !el.matches(".console-route"))
    .map((el) => `${el.tagName}: ${el.scrollTop}`))).toEqual([])
})
