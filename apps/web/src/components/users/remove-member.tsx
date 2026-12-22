import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { Loader2 } from "lucide-react"
import { useMe } from "@/components/auth/use-me"
import { ResourcePanel } from "@/components/layout/resource-workbench"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { agents as agentsApi, nodes as nodesApi, orgs as orgsApi, type ApiOrgMember } from "@/lib/api"
import { toOrg } from "@/lib/api/orgs"
import { isTokenActive } from "@/lib/api/agents"
import { ApiError } from "@/lib/api/core"
import { nodeLabel } from "@/lib/api/nodes"
import { useOrgRole, useOrgStore } from "@/store/org-store"
import { ReauthCancelled } from "@/store/reauth-store"

/**
 * Removing a member, or leaving: shown to whoever may do it (the owner for
 * anyone else, an admin for a plain member, anyone for themselves), and never
 * for an agent, which is deleted on its own page. Their
 * machines on the mesh and the agent tokens they made are offered to go with
 * them, all chosen at first.
 */
export function RemoveMember({ member, orgId, token }: { member: ApiOrgMember; orgId: string; token: string }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const role = useOrgRole()
  const workspace = useOrgStore((s) => s.currentOrg?.name)
  const { data: me } = useMe()
  const [open, setOpen] = useState(false)
  const { data: nodes = [], isPending: nodesPending, error: nodesError, refetch: refetchNodes } = useQuery({ queryKey: ["nodes", orgId], queryFn: () => nodesApi.list(orgId, token), enabled: open })
  const { data: agents = [], isPending: agentsPending, error: agentsError, refetch: refetchAgents } = useQuery({ queryKey: ["agents", orgId], queryFn: () => agentsApi.list(orgId, token), enabled: open })
  const [skipped, setSkipped] = useState<Set<string>>(new Set())

  // One already leaving the mesh is nothing left to choose.
  const theirs = nodes.filter((n) => n.owner_id === member.user_id && n.mesh_role === "mesh" && !n.removal_requested_at)
  const machines = theirs.filter((n) => n.os !== "phone")
  const phones = theirs.length - machines.length
  const tokens = agents.flatMap((a) => a.tokens.filter((t) => t.created_by === member.user_id && isTokenActive(t)).map((t) => ({ ...t, agent: a.name })))
  const chosen = (ids: string[]) => ids.filter((id) => !skipped.has(id))

  const self = me?.id === member.user_id
  // Only an admin lists the agents: someone else leaving is told what may remain.
  const tokensHidden = self && agentsError instanceof ApiError && agentsError.status === 403
  const unlisted = nodesError ?? (tokensHidden ? null : agentsError)
  const { mutate: remove, isPending, error, reset } = useMutation({
    mutationFn: () => orgsApi.removeMember(orgId, member.user_id, {
      remove_nodes: chosen(machines.map((n) => n.id)),
      revoke_agent_tokens: chosen(tokens.map((t) => t.id)),
    }, token),
    onSuccess: async () => {
      if (self) {
        // This workspace is no longer theirs: start again in one they still
        // have, so no "you were removed" shows for what they chose to leave.
        const left = await orgsApi.list(token).catch(() => [])
        if (left.length > 0) useOrgStore.getState().setOrgs(left.map(toOrg))
        window.location.assign(left.length > 0 ? "/" : "/no-workspace")
        return
      }
      for (const key of ["org-members", "members", "nodes", "agents", "mesh-access", "access-rules"]) qc.invalidateQueries({ queryKey: [key, orgId] })
      navigate({ to: "/users" })
    },
    // One of theirs may have gone meanwhile, which refuses the whole removal.
    onError: () => {
      refetchNodes()
      refetchAgents()
    },
  })

  // An agent is the only member with no email.
  if (!me || member.role === "owner" || !member.user_email) return null
  if (!self && role !== "owner" && !(role === "admin" && member.role === "member")) return null

  const toggle = (id: string) => setSkipped((s) => { const next = new Set(s); if (!next.delete(id)) next.add(id); return next })
  const close = () => { setOpen(false); setSkipped(new Set()); reset() }
  const name = member.user_name
  const check = "h-3.5 w-3.5 accent-primary"
  const row = "flex items-center gap-2.5 rounded-lg border border-border px-3 py-2 text-sm"

  return (
    <ResourcePanel
      title={self ? "Leave the workspace" : "Remove from the workspace"}
      description={self ? `Ends your access to ${workspace}. Your account and your other workspaces are kept.` : "Ends their access here. Their account and their other workspaces are kept."}
      className="border-destructive/40"
    >
      <div className="flex justify-end">
        <Button size="sm" variant="destructive" onClick={() => setOpen(true)}>{self ? "Leave the workspace…" : `Remove ${name}…`}</Button>
      </div>
      <Dialog open={open} onOpenChange={(o) => { if (!o) close() }}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{self ? `Leave ${workspace}?` : `Remove ${name} from the workspace?`}</DialogTitle>
            <DialogDescription>
              {self
                ? "You lose access to every project here, and the grants you were given are deleted."
                : `${name} loses access to every project here, and the grants they were given are deleted. You can invite them again, but their grants will have to be given back one by one.`}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 text-sm">
            {(machines.length > 0 || phones > 0) && (
              <section className="space-y-2">
                <h3 className="text-xs uppercase tracking-wide text-muted-foreground">{self ? "Your" : "Their"} machines on the mesh</h3>
                {machines.map((n) => (
                  <label key={n.id} className={row}>
                    <input type="checkbox" className={check} checked={!skipped.has(n.id)} onChange={() => toggle(n.id)} />
                    {nodeLabel(n)}
                    <span className="font-mono text-xs text-muted-foreground">{n.tailscale_ip}</span>
                  </label>
                ))}
                <p className="text-xs text-muted-foreground">
                  {machines.length > 0 && `Checked machines leave the mesh within a minute, or once Headscale answers, and a TCP port forwarded to one is paused. Unchecked ones stay as the workspace's own, acting as no one, and are not given back if ${self ? "you are" : "they are"} invited again. `}
                  {phones > 0 && (self ? "Your phones leave the network with you." : "Their phones leave the network with them.")}
                </p>
              </section>
            )}
            {tokens.length > 0 && (
              <section className="space-y-2">
                <h3 className="text-xs uppercase tracking-wide text-muted-foreground">Agent tokens {self ? "you" : "they"} created</h3>
                {tokens.map((t) => (
                  <label key={t.id} className={row}>
                    <input type="checkbox" className={check} checked={!skipped.has(t.id)} onChange={() => toggle(t.id)} />
                    {t.name}
                    <span className="font-mono text-xs text-muted-foreground">{t.token_prefix}…</span>
                    <span className="ml-auto text-xs text-muted-foreground">{t.agent}</span>
                  </label>
                ))}
                <p className="text-xs text-muted-foreground">
                  {self ? "You" : "They"} may have kept a copy. Checked tokens are revoked; anything using them stops working.
                </p>
              </section>
            )}
            {tokensHidden && (
              <p className="text-xs text-muted-foreground">
                If you created agent tokens here, they keep working. Ask an admin to revoke them on the Connectors page.
              </p>
            )}
            {unlisted && (
              <div role="alert" className="flex items-center gap-3 text-xs text-destructive">
                <span className="flex-1">Could not list {self ? "your" : "their"} machines and agent tokens, so nothing can be removed yet: {unlisted.message}</span>
                <Button size="sm" variant="outline" onClick={() => { refetchNodes(); refetchAgents() }}>Try again</Button>
              </div>
            )}
            <p className="border-t border-border pt-3 text-xs text-muted-foreground">
              {self ? "Your" : "Their"} AI assistant connections to this workspace are disconnected. A terminal already open stays open until it is closed.
              {self
                ? " If this is your only workspace, you are also signed out of the console and the CLI everywhere."
                : " If this is their only workspace, they are also signed out of the console and the CLI everywhere."}
            </p>
            {error && !(error instanceof ReauthCancelled) && <p role="alert" className="text-xs text-destructive">{error.message}</p>}
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={close}>Cancel</Button>
            {/* Not before what goes with them is listed: it would all stay. */}
            <Button variant="destructive" disabled={isPending || nodesPending || agentsPending || !!unlisted} onClick={() => remove()}>
              {isPending && <Loader2 className="size-3.5 animate-spin" />}
              {self ? "Leave the workspace" : `Remove ${name}`}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </ResourcePanel>
  )
}
