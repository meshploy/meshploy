/**
 * Where to go after signing in: a path on this console, never another site.
 * A page that needs a session sends people here with it, so they come back.
 */
export function safeNext(next: unknown): string | undefined {
  if (typeof next !== "string" || !next.startsWith("/") || next.startsWith("//") || next.startsWith("/\\")) return undefined
  return next
}

/**
 * The page to come back to after signing in, from where someone was when their
 * session was found missing or spent: nothing for the home page, the sign-in
 * pages themselves, or anything safeNext refuses.
 */
export function returnHere(href: string): string | undefined {
  const path = href.split(/[?#]/)[0]
  if (path === "/" || path === "/login" || path === "/register") return undefined
  return safeNext(href)
}
