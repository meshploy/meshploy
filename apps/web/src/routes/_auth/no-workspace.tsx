import { createFileRoute, redirect, useNavigate } from "@tanstack/react-router"
import { useMe } from "@/components/auth/use-me"
import { useSignOut } from "@/components/auth/use-sign-out"
import { Button } from "@/components/ui/button"
import { orgs } from "@/lib/api"
import { ApiError } from "@/lib/api/core"
import { useAuthStore } from "@/store/auth-store"

export const Route = createFileRoute("/_auth/no-workspace")({
  // Only for someone signed in who really is in no workspace.
  beforeLoad: async () => {
    const { token, clearAuth } = useAuthStore.getState()
    if (!token) throw redirect({ to: "/login" })
    const mine = await orgs.list(token).catch((err) => {
      // Left in none, their sessions were ended with it: they sign in again.
      if (err instanceof ApiError && err.status === 401) {
        clearAuth()
        throw redirect({ to: "/login" })
      }
      throw err
    })
    if (mine.length > 0) throw redirect({ to: "/" })
  },
  component: NoWorkspacePage,
})

/**
 * Someone signed in who belongs to no workspace on this server: never in one,
 * or removed from the one they were in. There is nothing to show them but how
 * to get back in.
 */
function NoWorkspacePage() {
  const signOut = useSignOut()
  const navigate = useNavigate()
  const { data: me } = useMe()

  return (
    <div className="space-y-4 sm:rounded-xl sm:border sm:border-border/60 sm:bg-card sm:p-6">
      <div className="space-y-2.5">
        <h2 className="text-xl sm:text-base font-semibold text-foreground">You're not in any workspace</h2>
        <p className="text-sm text-muted-foreground leading-relaxed">
          You're signed in{me && <> as <span className="font-medium text-foreground">{me.email}</span></>}, but you don't belong to any workspace on this server, or you were removed from the one you were in.
        </p>
        <p className="text-sm text-muted-foreground leading-relaxed">
          Ask an admin of the workspace for an invitation. Its link will add you back.
        </p>
      </div>
      <Button className="w-full" onClick={() => navigate({ to: "/account" })}>Your account</Button>
      <Button variant="outline" className="w-full" onClick={() => signOut({ to: "/login" })}>Sign out</Button>
    </div>
  )
}
