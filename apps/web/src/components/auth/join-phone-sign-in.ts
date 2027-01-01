/** The sign-in page, returning to the confirmation with the same key. */
export function joinPhoneSignIn(key: string) {
  return `/login?next=${encodeURIComponent(`/join-phone?key=${encodeURIComponent(key)}`)}`
}
