import { createFileRoute, redirect } from "@tanstack/react-router"
import { useAuthStore } from "@/store/auth-store"
import { JoinPhoneConfirm, JoinPhoneGuide } from "@/components/auth/join-phone"
import { joinPhoneSignIn } from "@/components/auth/join-phone-sign-in"

// The link an admin sends opens the steps, for anyone. Tailscale's app then
// opens the same page with a key, which needs the person signed in.

export const Route = createFileRoute("/_auth/join-phone")({
  validateSearch: (search: Record<string, unknown>): { key?: string } => ({
    key: typeof search.key === "string" && search.key ? search.key : undefined,
  }),
  beforeLoad: ({ search }) => {
    if (search.key && !useAuthStore.getState().token) throw redirect({ href: joinPhoneSignIn(search.key) })
  },
  component: JoinPhonePage,
})

function JoinPhonePage() {
  const { key } = Route.useSearch()
  return key ? <JoinPhoneConfirm joinKey={key} /> : <JoinPhoneGuide />
}
