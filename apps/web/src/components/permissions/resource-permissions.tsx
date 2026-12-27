import { useEffect, useState, type ReactNode } from "react"
import { rebaseKeys, useConfigDraft, useConfigSave } from "@/components/layout/config-save-bar"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Lock, Loader2, Plus } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select"
import {
  agents as agentsApi,
  orgs as orgsApi,
  nodes as nodesApi,
  type MemberReach,
  permissions as permissionsApi,
  type PermissionsWithUserDTO,
  viaText,
  RESOURCE_ACTIONS,
  type ResourceAction,
  type ResourceType,
} from "@/lib/api"
import { cn } from "@/lib/utils"
import { useIsAdmin } from "@/store/org-store"
import { MeshReachLine } from "./mesh-reach-line"

interface Props {
  orgId: string
  projectId: string
  /** A project's own tab, with projectId its parent when it is a level (else empty). */
  resourceType: "project" | "production" | "service" | "stack" | "job"
  resourceId: string
  /** Its name, for the title of "Give access". */
  resourceName?: string
  token: string
}

interface CombinedUserGrant {
  userId: string
  userName: string
  userEmail: string
  resourceActions: Set<ResourceAction>
  /** Actions that come from somewhere other than this tab, by where: locked here. */
  lockedVia: Map<ResourceAction, string>
}

function buildCombinedGrants(
  projectRows: PermissionsWithUserDTO[],
  productionRows: PermissionsWithUserDTO[],
  resourceRows: PermissionsWithUserDTO[],
): Map<string, CombinedUserGrant> {
  const map = new Map<string, CombinedUserGrant>()

  const entry = (row: PermissionsWithUserDTO) => {
    let e = map.get(row.user_id)
    if (!e) {
      e = { userId: row.user_id, userName: row.user_name, userEmail: row.user_email,
        resourceActions: new Set(), lockedVia: new Map() }
      map.set(row.user_id, e)
    }
    return e
  }
  for (const [rows, where] of [[projectRows, "the project"], [productionRows, "production"]] as const) {
    for (const row of rows) {
      const e = entry(row)
      if (!e.lockedVia.has(row.action)) e.lockedVia.set(row.action, row.via ? `${viaText(row.via)}, on ${where}` : where)
    }
  }
  for (const row of resourceRows) {
    const e = entry(row)
    if (row.via) {
      if (!e.lockedVia.has(row.action)) e.lockedVia.set(row.action, viaText(row.via))
    } else {
      e.resourceActions.add(row.action)
    }
  }
  return map
}

export function ResourcePermissionsSection({ orgId, projectId, resourceType, resourceId, resourceName, token }: Props) {
  const [adding, setAdding] = useState(false)
  const isAdmin = useIsAdmin()
  // A name opens the person's page, an agent's its own: there for owners and admins.
  const { data: agentList = [] } = useQuery({ queryKey: ["agents", orgId], queryFn: () => agentsApi.list(orgId, token), enabled: isAdmin })
  const agentIds = new Set(agentList.map((a) => a.id))
  const qc = useQueryClient()
  const resourceQueryKey = ["resource-permissions", orgId, resourceType, resourceId]
  const projectQueryKey = ["resource-permissions", orgId, "project", projectId]

  const { data: resourceRows = [], isLoading: resourceLoading, error: resourceError, isLoadingError: resourceUnread } = useQuery({
    queryKey: resourceQueryKey,
    queryFn: () => permissionsApi.listForResource(orgId, resourceType, resourceId, token),
    enabled: !!orgId && !!resourceId,
  })

  const { data: projectRows = [], isLoading: projectLoading, error: projectError, isLoadingError: projectUnread } = useQuery({
    queryKey: projectQueryKey,
    queryFn: () => permissionsApi.listForResource(orgId, "project", projectId, token),
    enabled: !!orgId && !!projectId,
  })

  // Production given alone reaches what is in it too. A level's id has none.
  const { data: productionRows = [], isLoading: productionLoading, error: productionError, isLoadingError: productionUnread } = useQuery({
    queryKey: ["resource-permissions", orgId, "production", projectId],
    queryFn: () => permissionsApi.listForResource(orgId, "production", projectId, token),
    enabled: !!orgId && !!projectId && resourceType !== "project" && resourceType !== "production",
  })

  // Whether each member's own machines reach this on the mesh. Jobs have no
  // ports to reach; only admins change it.
  const meshKind = resourceType === "service" || resourceType === "stack" ? resourceType : null
  const reachKey = ["mesh-reach", orgId, resourceType, resourceId]
  const { data: reachRows = [] } = useQuery({
    queryKey: reachKey,
    queryFn: () => nodesApi.meshReach(orgId, meshKind!, resourceId, token),
    enabled: !!orgId && !!resourceId && !!meshKind && isAdmin,
  })
  const reachByUser = new Map<string, MemberReach>(reachRows.map((r) => [r.user_id, r]))
  const setReach = useMutation({
    mutationFn: ({ userId, reach }: { userId: string; reach: boolean }) =>
      nodesApi.setMeshReach(orgId, { user_id: userId, resource_type: meshKind!, resource_id: resourceId, reach }, token),
    onSettled: () => {
      qc.invalidateQueries({ queryKey: reachKey })
      qc.invalidateQueries({ queryKey: ["mesh-access", orgId] })
    },
  })

  // Changes are a draft until Save, as on a person's page.
  const savedKeys = resourceRows.filter((r) => !r.via).map((r) => `${r.user_id}|${r.action}`).sort()
  const draft = useConfigDraft(savedKeys)
  const savedJSON = JSON.stringify(savedKeys)
  const { sync } = draft
  useEffect(() => sync(JSON.parse(savedJSON), rebaseKeys), [sync, savedJSON])
  useConfigSave(resourceType === "production" ? "Access to production only" : "Access", draft, async () => {
    const body = (action: string) => ({ resource_type: resourceType as ResourceType, resource_id: resourceId, action: action as ResourceAction })
    try {
      for (const k of draft.value.filter((k) => !savedKeys.includes(k))) {
        const [userId, action] = k.split("|")
        await permissionsApi.grant(orgId, userId, body(action), token)
      }
      for (const k of savedKeys.filter((k) => !draft.value.includes(k))) {
        const [userId, action] = k.split("|")
        await permissionsApi.revoke(orgId, userId, body(action), token)
      }
    } finally {
      // A failure half way too: what was given before it is given.
      await Promise.all([
        qc.invalidateQueries({ queryKey: resourceQueryKey }),
        qc.invalidateQueries({ queryKey: reachKey }),
        qc.invalidateQueries({ queryKey: ["member-permissions", orgId] }),
      ])
    }
  })

  if (resourceLoading || projectLoading || productionLoading) {
    return (
      <div className="flex items-center gap-2 text-muted-foreground text-sm">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        <span>Loading…</span>
      </div>
    )
  }

  if (resourceUnread || projectUnread || productionUnread) {
    return <p role="alert" className="text-sm text-destructive">Could not load who has access: {(resourceError ?? projectError ?? productionError)?.message}</p>
  }

  // A level is a project of its own, under another.
  const wholeProject = resourceType === "project" && !projectId
  const what = resourceType === "production" ? "production" : resourceType === "project" && projectId ? "this level" : `this ${resourceType}`
  const combinedMap = buildCombinedGrants(projectRows, productionRows, resourceRows)
  const userGrants = Array.from(combinedMap.values()).map((u) => ({
    ...u,
    resourceActions: new Set(draft.value.filter((k) => k.startsWith(`${u.userId}|`)).map((k) => k.split("|")[1] as ResourceAction)),
  }))

  return (
    <div className="space-y-4">
      {/* The page above it gives the heading. */}
      <div className="flex items-center justify-between gap-3">
        <p className="text-xs text-muted-foreground">
          {!wholeProject && <Lock className="inline h-3 w-3 mr-0.5 mb-0.5" />}
          {resourceType === "project"
            ? projectId ? "Locked ones come from the project above. The others apply to this level and all in it." : "Applies to everything in this project and its levels."
            : <>Locked ones come from the project{productionRows.length > 0 && " or its production"}. The others apply to {what} only.</>}
        </p>
        {isAdmin && (
          <Button size="sm" variant="outline" onClick={() => setAdding(true)}><Plus className="size-3.5" />Give access</Button>
        )}
      </div>
      {adding && (
        <AddMemberDialog orgId={orgId} token={token} resourceType={resourceType} resourceId={resourceId}
          what={what} wholeProject={wholeProject} title={`Give access to ${resourceName ?? what}`} listed={new Set(userGrants.map((u) => u.userId))}
          onClose={() => setAdding(false)}
          onAdded={() => { qc.invalidateQueries({ queryKey: resourceQueryKey }); qc.invalidateQueries({ queryKey: reachKey }); qc.invalidateQueries({ queryKey: ["member-permissions", orgId] }) }} />
      )}

      {userGrants.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border/50 py-8 flex flex-col items-center gap-2 text-muted-foreground">
          <p className="text-xs">No one besides owners and admins.</p>
          <p className="text-xs">Give access to a member or an agent to let them work on {resourceType === "production" ? "production alone" : what}.</p>
        </div>
      ) : (
        <div className="console-record-list rounded-xl border border-border overflow-hidden divide-y divide-border/40">
          {userGrants.map((user) => (
            <UserGrantRow
              key={user.userId}
              user={user}
              link={!isAdmin ? undefined : agentIds.has(user.userId)
                ? <Link to="/agents/$agentId" params={{ agentId: user.userId }} className={NAME_LINK}>{user.userName}</Link>
                : <Link to="/users/$userId" params={{ userId: user.userId }} className={NAME_LINK}>{user.userName}</Link>}
              onToggle={(action) => {
                const k = `${user.userId}|${action}`
                draft.setValue((d) => d.includes(k) ? d.filter((x) => x !== k) : [...d, k].sort())
              }}
              reach={reachByUser.get(user.userId)}
              reachPending={setReach.isPending && setReach.variables?.userId === user.userId}
              onReach={(reach) => setReach.mutate({ userId: user.userId, reach })}
            />
          ))}
        </div>
      )}
    </div>
  )
}

const NAME_LINK = "underline decoration-muted-foreground/40 underline-offset-4 hover:decoration-foreground"

function UserGrantRow({ user, link, onToggle, reach, reachPending, onReach }: {
  user: CombinedUserGrant
  /** The name as a link to the person's page, where there is one. */
  link?: ReactNode
  onToggle: (action: ResourceAction) => void
  reach?: MemberReach
  reachPending: boolean
  onReach: (reach: boolean) => void
}) {
  const initials = user.userName.split(" ").map((p) => p[0]).join("").slice(0, 2).toUpperCase()

  return (
    <div className="space-y-3 px-4 py-4">
    <div className="flex flex-wrap items-center gap-3">
      <div className="flex items-center justify-center w-8 h-8 rounded-full bg-primary/10 shrink-0">
        <span className="text-xs font-semibold text-primary">{initials || "?"}</span>
      </div>
      <div className="flex-1 min-w-0">
        <p className="text-sm font-medium">{link ?? user.userName}</p>
        <p className="text-xs text-muted-foreground">{user.userEmail}</p>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {RESOURCE_ACTIONS.map((action) => {
          const lockedVia = user.lockedVia.get(action)
          const fromResource = user.resourceActions.has(action)

          if (lockedVia && !fromResource) {
            // Locked: granted on the project, or from another source, and
            // changed there.
            return (
              <span
                key={action}
                title={`Granted via ${lockedVia}`}
                className="h-6 px-2.5 text-[11px] font-medium rounded-md border border-border/30 bg-muted/30 text-muted-foreground/50 flex items-center gap-1 cursor-default select-none"
              >
                <Lock className="h-2.5 w-2.5" />
                {action}
              </span>
            )
          }

          // Toggleable - resource-level only
          return (
            <button
              key={action}
              type="button"
              onClick={() => onToggle(action)}
              aria-pressed={fromResource}
              aria-label={`${fromResource ? "Revoke" : "Grant"} ${action} ${fromResource ? "from" : "to"} ${user.userName}`}
              className={cn(
                "h-6 px-2.5 text-[11px] font-medium rounded-md border transition-colors select-none",
                fromResource
                  ? "bg-primary/15 text-primary border-primary/30 hover:bg-primary/25"
                  : "bg-transparent text-muted-foreground/35 border-border/30 hover:text-muted-foreground/70 hover:border-border/60",
                "cursor-pointer"
              )}
            >
              {action}
            </button>
          )
        })}
      </div>
    </div>
    {reach && <MeshReachLine reach={reach} pending={reachPending} onChange={onReach} />}
    </div>
  )
}

/**
 * Gives a member or an agent access to one resource alone, with no grant on
 * its project. Owners and admins already have it, and whoever is listed is
 * changed in the list: neither is offered.
 */
function AddMemberDialog({ orgId, token, resourceType, resourceId, what, wholeProject, title, listed, onClose, onAdded }: {
  orgId: string; token: string; resourceType: ResourceType; resourceId: string; what: string; title: string
  /** It covers a project and its levels, not one resource or level alone. */
  wholeProject: boolean
  listed: Set<string>; onClose: () => void; onAdded: () => void
}) {
  const members = useQuery({ queryKey: ["members", orgId], queryFn: () => orgsApi.listMembers(orgId, token) })
  const agents = useQuery({ queryKey: ["agents", orgId], queryFn: () => agentsApi.list(orgId, token) })
  const agentIds = new Set((agents.data ?? []).map((a) => a.id))
  const [who, setWho] = useState("")
  // Who was picked stays, though a failure half way has them listed by now.
  const offered = (id: string) => id === who || !listed.has(id)
  const people = (members.data ?? []).filter((m) => m.role === "member" && !agentIds.has(m.user_id) && offered(m.user_id))
  const bots = (agents.data ?? []).filter((a) => a.role === "member" && offered(a.id))
  // view at first: without it they could not see the resource in the console.
  const [actions, setActions] = useState<Set<ResourceAction>>(new Set(["view"]))
  const add = useMutation({
    mutationFn: async () => {
      for (const action of RESOURCE_ACTIONS.filter((a) => actions.has(a))) {
        await permissionsApi.grant(orgId, who, { resource_type: resourceType, resource_id: resourceId, action }, token)
      }
    },
    onSuccess: onClose,
    // A failure half way too: what was given before it is given.
    onSettled: onAdded,
  })
  const name = (id: string) => people.find((m) => m.user_id === id)?.user_name ?? bots.find((a) => a.id === id)?.name ?? ""
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{wholeProject
            ? "They get what you pick on everything in this project and its levels."
            : `They get what you pick on ${what} alone, and nothing else in its project.`}</DialogDescription>
        </DialogHeader>
        <div className="space-y-4">
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-muted-foreground">Member or agent</p>
            <Select value={who} onValueChange={(v) => setWho(v ?? "")}>
              <SelectTrigger aria-label="Member or agent" className="w-full h-9 text-sm bg-muted/20 border-border/60">
                <SelectValue>{who ? name(who) : <span className="text-muted-foreground">Choose who</span>}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {people.length > 0 && (
                  <SelectGroup>
                    <SelectLabel>Members</SelectLabel>
                    {people.map((m) => <SelectItem key={m.user_id} value={m.user_id}>{m.user_name || m.user_email}</SelectItem>)}
                  </SelectGroup>
                )}
                {bots.length > 0 && (
                  <SelectGroup>
                    <SelectLabel>Agents</SelectLabel>
                    {bots.map((a) => <SelectItem key={a.id} value={a.id}>{a.name}</SelectItem>)}
                  </SelectGroup>
                )}
              </SelectContent>
            </Select>
            {people.length === 0 && bots.length === 0 && (
              <p className="text-xs text-muted-foreground">Everyone who is not an owner or an admin is already listed.</p>
            )}
          </div>
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-muted-foreground">What they may do</p>
            <div className="flex flex-wrap gap-1.5">
              {RESOURCE_ACTIONS.map((a) => (
                <button key={a} type="button" aria-pressed={actions.has(a)}
                  onClick={() => setActions((s) => { const n = new Set(s); if (!n.delete(a)) n.add(a); return n })}
                  className={cn("h-7 px-3 text-xs font-medium rounded-md border transition-colors cursor-pointer",
                    actions.has(a) ? "bg-primary/15 text-primary border-primary/30" : "text-muted-foreground border-border/50 hover:text-foreground")}>
                  {a}
                </button>
              ))}
            </div>
          </div>
          {add.error && <p className="text-xs text-destructive">{add.error.message}</p>}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>Cancel</Button>
          <Button disabled={!who || actions.size === 0 || add.isPending} onClick={() => add.mutate()}>
            {add.isPending && <Loader2 className="size-3 animate-spin" />}Add
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
