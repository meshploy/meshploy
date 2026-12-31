/** This page's address with a code, for a sign-in to return to. */
export function cliLoginHref(path: string, code?: string) {
  return code ? `${path}?code=${encodeURIComponent(code)}` : path
}
