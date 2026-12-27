import { useNavigate, type NavigateOptions } from "@tanstack/react-router"
import { auth } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

/**
 * Signs out here and on the server, so the token stops working wherever it
 * is; the browser forgets it whatever the answer. Then goes to `to`, if given.
 */
export function useSignOut() {
  const navigate = useNavigate()
  return (to?: NavigateOptions) => {
    const { token, clearAuth } = useAuthStore.getState()
    if (token) auth.logout(token).catch(() => {})
    clearAuth()
    useOrgStore.getState().reset()
    if (to) navigate(to)
  }
}
