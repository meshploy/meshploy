import { create } from "zustand"

/** The API's answer when the person must confirm it's them first (packages/server/handler/reauth.go). */
export const REAUTH_REQUIRED = "Reauthentication required"

interface ReauthState {
  /** Settles the request waiting on the person: true once they confirmed. */
  pending: ((confirmed: boolean) => void) | null
}

export const useReauthStore = create<ReauthState>(() => ({ pending: null }))

/** Opens "Confirm it's you" and resolves once the person confirmed or gave up. */
export function askReauth(): Promise<boolean> {
  useReauthStore.getState().pending?.(false)
  return new Promise((resolve) => useReauthStore.setState({ pending: resolve }))
}

/**
 * A request the person chose not to confirm: given up, not failed. Its message
 * is empty, so an error shown as plain text shows nothing; one in a box has to
 * leave it out, or the box shows empty.
 */
export class ReauthCancelled extends Error {
  constructor() {
    super("")
    this.name = "ReauthCancelled"
  }
}
