import { useNavigate } from "@tanstack/react-router"
import { Button } from "@/components/ui/button"
import { useOrgStore } from "@/store/org-store"
import { useTabStore } from "@/store/tab-store"
import type { Org } from "@/types"

/**
 * In place of the page when the workspace someone was in is gone from their
 * list (they were removed, or left) and others remain: nothing of it is shown,
 * and they choose where to carry on rather than being moved without a word.
 */
export function LostWorkspace({ lost, remaining }: { lost: Org; remaining: Org[] }) {
  const navigate = useNavigate()
  // Home first: the page and the tab behind the card are the lost workspace's.
  const carryOnIn = async (o: Org) => {
    await navigate({ to: "/" })
    useTabStore.getState().setActiveTab(null)
    useOrgStore.getState().setCurrentOrg(o)
  }
  return (
    <div className="mx-auto my-16 max-w-xl px-6">
      <div className="rounded-xl border border-destructive/40 bg-destructive/5 p-6">
        <h2 className="text-base font-semibold text-foreground">You no longer have access to {lost.name}</h2>
        <p className="mt-1.5 text-sm text-muted-foreground leading-relaxed">
          You're not a member of it any more, so nothing of it is shown. Choose one of your other workspaces to carry on.
        </p>
        <div className="mt-4 flex flex-wrap gap-2">
          {remaining.map((o) => (
            <Button key={o.id} variant="outline" onClick={() => carryOnIn(o)}>{o.name}</Button>
          ))}
        </div>
      </div>
    </div>
  )
}
