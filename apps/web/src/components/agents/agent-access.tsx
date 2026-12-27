import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query"
import { Check, ChevronDown, ChevronRight, CircleDot, Lock, Minus } from "lucide-react"
import { Fragment, useEffect, useRef, useState, type ReactNode } from "react"
import { Link } from "@tanstack/react-router"
import { rebaseKeys, useConfigDraft, useConfigSave } from "@/components/layout/config-save-bar"
import { buildOverrideMap, buildProjectGrantMap, buildProjectViaMap, groupByResource } from "@/components/permissions/grants"
import {
  agents as agentsApi,
  permissions as permissionsApi,
  projects as projectsApi,
  services as servicesApi,
  stacks as stacksApi,
  jobs as jobsApi,
  RESOURCE_ACTIONS,
  type AgentDTO,
  type AgentRole,
  type ResourceAction,
  type ResourceType,
  type ApiPermission,
  type PermissionBody,
} from "@/lib/api"
import { Switch } from "@/components/ui/switch"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { cn } from "@/lib/utils"

type Mark = "yes" | "from" | "no" | "ask" | "part"

const MARK_LABEL: Record<Mark, string> = {
  yes: "allowed",
  no: "not allowed",
  ask: "needs “Actions that ask to confirm” on",
  part: "granted on some of it",
  from: "from above, changed there",
}

function MarkIcon({ mark, label }: { mark: Mark; label?: string }) {
  const Icon = mark === "yes" || mark === "from" ? Check : mark === "ask" ? Lock : mark === "part" ? CircleDot : Minus
  const text = label ?? MARK_LABEL[mark]
  return (
    <span role="img" aria-label={text} title={text}
      className={cn("inline-flex size-5 items-center justify-center rounded-md",
        mark === "yes" && "bg-emerald-500/15 text-emerald-400",
        mark === "part" && "bg-emerald-500/10 text-emerald-400/80",
        // Given by the project or the level above: a check that cannot be clicked here.
        mark === "from" && "border border-dashed border-emerald-500/35 text-emerald-400/55",
        mark === "ask" && "bg-amber-500/15 text-amber-400",
        mark === "no" && "text-muted-foreground/50")}>
      <Icon className="size-3" strokeWidth={2.6} />
    </span>
  )
}

/** The workspace areas a member sees and only an admin changes. */
const WORKSPACE = ["Nodes, mesh and domains", "Integrations and notifications", "Members and agents"]
/**
 * What asks a person to confirm it's them, and an agent only when allowed, in
 * a few rows: who may do it at all (the admin role or an action on a
 * project), and what each holds, listed on hover. Deleting the workspace and
 * the mesh policy are the owner's, and handing an agent power a person's:
 * no agent does them, so they are not offered. Kept by hand in step with the
 * server's calls to requireReauth.
 */
const CONFIRMED_ROWS: { label: string; needs: "admin" | ResourceAction; holds: string[] }[] = [
  { label: "Members", needs: "admin", holds: ["Remove a member"] },
  { label: "Backups", needs: "admin", holds: ["Remove where backups go", "Restore the system database, delete or pause its backup schedule, or keep its backups for fewer days"] },
  { label: "Unowned workloads", needs: "admin", holds: ["Remove a workload no service owns, with its data (in production)"] },
  { label: "Wipe or restore a database", needs: "deploy", holds: ["Wipe a database, or restore a backup over it (in production)", "Destroy a stack that holds a database, or with its volumes (in production)"] },
  { label: "Write to a database", needs: "update", holds: ["Write to a database from the Explorer (in production)", "Delete or pause its backup schedule, or keep its backups for fewer days (in production)"] },
  {
    label: "Delete data",
    needs: "delete",
    holds: ["Delete a database, a volume or a project (in production)"],
  },
]

export interface ProjectAccess {
  id: string
  name: string
  slug: string
  /** Its levels below production. */
  levels?: { id: string; name: string }[]
  granted: Set<ResourceAction>
  /** Granted from somewhere else: shown, not changed here. */
  via: Map<ResourceAction, string>
  /** What is granted on a service, stack or job inside it, or on one of its levels. */
  inside: ReturnType<typeof groupByResource>
  /** Actions granted on something inside it in production: what asks to confirm. */
  insideProduction: Set<ResourceAction>
}

/** What a toggle grants or revokes: a project, or something inside one. */
export interface GrantTarget {
  type: Exclude<ResourceType, "route">
  /** Production is named by its project's id. */
  id: string
}

/** Grants changed in the table, kept as a draft by its page. */
type Edit = {
  has: (type: GrantTarget["type"], id: string, action: ResourceAction) => boolean
  /** env: the project or level a resource is in, when it is one. */
  toggle: (target: GrantTarget, action: ResourceAction, env?: string) => void
}

const LINK = "underline decoration-muted-foreground/40 underline-offset-4 hover:decoration-foreground"

/** The name of a service, stack or job, opening its Access tab. */
function ResourceLink({ type, project, id, children }: { type: string; project: string; id: string; children: ReactNode }) {
  switch (type) {
    case "service": return <Link to="/projects/$id/services/$serviceId/permissions" params={{ id: project, serviceId: id }} className={LINK}>{children}</Link>
    case "stack": return <Link to="/projects/$id/stacks/$stackId/permissions" params={{ id: project, stackId: id }} className={LINK}>{children}</Link>
    case "job": return <Link to="/projects/$id/jobs/$jobId/permissions" params={{ id: project, jobId: id }} className={LINK}>{children}</Link>
    default: return children
  }
}

/** A row's cells: a box to tick, or a mark where the action is given from above. env: the project or level a resource is in. */
const grantMarks = (edit: Edit, target: GrantTarget, name: string, above: (a: ResourceAction) => string | null, env?: string) => (a: ResourceAction) => {
  const from = above(a)
  if (from) return <MarkIcon mark="from" label={`allowed, ${from}`} />
  const has = edit.has(target.type, target.id, a)
  return <TickBox label={`${has ? "Revoke" : "Grant"} ${a} on ${name}`} ticked={has} onClick={() => edit.toggle(target, a, env)} />
}

/** A row under a project: a service, database, stack or job, or what another source gives. */
function InsideRow({ kind, name, marks }: { kind: string; name: ReactNode; marks: (a: ResourceAction) => ReactNode }) {
  return (
    <tr className="bg-muted/10 text-[12.5px]">
      <td className="pl-9 pr-3.5"><span className="block truncate"><span className="text-muted-foreground">{kind}</span> {name}</span></td>
      {RESOURCE_ACTIONS.map((a) => <td key={a} className="text-center">{marks(a)}</td>)}
    </tr>
  )
}

/** A level's or production's heading inside an unfolded project. */
function EnvRow({ label, name, open, onFlip, marks }: {
  label: string; name: ReactNode; open: boolean; onFlip: () => void; marks?: (a: ResourceAction) => ReactNode
}) {
  return (
    <tr className="bg-muted/20 text-[11.5px]">
      <td className="pl-5 pr-3.5 font-medium text-muted-foreground">
        <span className="flex items-center gap-1">
          <button type="button" onClick={onFlip} aria-expanded={open} aria-label={`${open ? "Hide" : "Show"} what is in ${label}`}
            className="inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-md hover:bg-accent hover:text-foreground">
            {open ? <ChevronDown className="size-3" /> : <ChevronRight className="size-3" />}
          </button>
          {name}
        </span>
      </td>
      {RESOURCE_ACTIONS.map((a) => <td key={a} className="text-center">{marks?.(a)}</td>)}
    </tr>
  )
}

/**
 * The services, databases, stacks and jobs of one project or level, fetched
 * when unfolded, with what the agent may do on each: marked when it comes from
 * above (the project, its level, its role), else ticked here for it alone.
 */
function ResourceRows({ orgId, token, envId, above, edit }: {
  orgId: string; token: string; envId: string
  above: (a: ResourceAction) => string | null
  edit: Edit
}) {
  const [svcs, stks, jbs] = useQueries({
    queries: [
      { queryKey: ["services", orgId, envId], queryFn: () => servicesApi.list(orgId, envId, token) },
      { queryKey: ["stacks", orgId, envId], queryFn: () => stacksApi.list(orgId, envId, token) },
      { queryKey: ["jobs", orgId, envId], queryFn: () => jobsApi.list(orgId, envId, token) },
    ],
  })
  const empty = (text: string) => (
    <tr className="bg-muted/10 text-[12.5px] text-muted-foreground"><td className="pl-9" colSpan={RESOURCE_ACTIONS.length + 1}>{text}</td></tr>
  )
  if (svcs.isPending || stks.isPending || jbs.isPending) return empty("Loading…")
  const rows = [
    ...(svcs.data ?? []).map((x) => ({ type: "service" as const, kind: x.type === "database" ? "database" : "service", id: x.id, name: x.name })),
    ...(stks.data ?? []).map((x) => ({ type: "stack" as const, kind: "stack", id: x.id, name: x.name })),
    ...(jbs.data ?? []).map((x) => ({ type: "job" as const, kind: "job", id: x.id, name: x.name })),
  ]
  if (!rows.length) return empty("Nothing here yet.")
  return <>{rows.map(({ type, kind, id, name }) => (
    <InsideRow key={id} kind={kind} marks={grantMarks(edit, { type, id }, name, above, envId)}
      name={<ResourceLink type={type} project={envId} id={id}>{name}</ResourceLink>} />
  ))}</>
}

/**
 * Everything in a project, by level when it has levels: production, then
 * each level, with what is granted on the whole of it. A grant on the project
 * covers them all.
 */
function ProjectInside({ orgId, token, project: p, admin, edit, envOf }: {
  orgId: string; token: string; project: ProjectAccess; admin: boolean; edit: Edit
  /** The project or level a resource is in. */
  envOf: (id: string) => string | undefined
}) {
  const fromProject = (a: ResourceAction) => admin ? "from its role" : p.granted.has(a) || p.via.has(a) ? "from the project" : null
  const levels = p.levels ?? []
  // With levels, each one folds by itself, folded at first: its resources load when opened.
  const [openEnv, setOpenEnv] = useState<Set<string>>(new Set())
  const flipEnv = (id: string) => setOpenEnv((s) => { const n = new Set(s); if (!n.delete(id)) n.add(id); return n })
  // Given on a level, or on production, by another source.
  const viaOn = (id: string, a: ResourceAction) => p.inside.find((r) => r.via && r.resourceId === id && r.actions.includes(a))?.via
  const inProduction = (a: ResourceAction) => edit.has("production", p.id, a) || !!viaOn(p.id, a)
  // Without levels, production is the whole project; granted alone earlier, it still shows.
  const apart = levels.length > 0 || RESOURCE_ACTIONS.some(inProduction)
  const envMarks = (type: "project" | "production", id: string, name: string) => grantMarks(edit, { type, id }, name, (a) => {
    const via = viaOn(id, a)
    return fromProject(a) ?? (via ? `via ${via}` : null)
  })
  const alone = <span className="font-normal"> · this level only</span>
  return (
    <>
      {apart && <EnvRow label={`production of ${p.name}`} name={<>production{alone}</>} open={openEnv.has(p.id)} onFlip={() => flipEnv(p.id)}
        marks={envMarks("production", p.id, `production of ${p.name}`)} />}
      {(!apart || openEnv.has(p.id)) && <ResourceRows orgId={orgId} token={token} envId={p.id} above={(a) => fromProject(a) ?? (inProduction(a) ? "from production" : null)} edit={edit} />}
      {levels.map((l) => {
        const onLevel = (a: ResourceAction) => edit.has("project", l.id, a) || !!viaOn(l.id, a)
        return (
          <Fragment key={l.id}>
            <EnvRow label={`${l.name} of ${p.name}`} name={<><Link to="/projects/$id" params={{ id: l.id }} className={LINK}>{l.name}</Link>{alone}</>}
              open={openEnv.has(l.id)} onFlip={() => flipEnv(l.id)}
              marks={envMarks("project", l.id, l.name)} />
            {openEnv.has(l.id) && <ResourceRows orgId={orgId} token={token} envId={l.id} above={(a) => fromProject(a) ?? (onLevel(a) ? "from the level" : null)} edit={edit} />}
          </Fragment>
        )
      })}
      {/* What is granted through another source still shows. */}
      {p.inside.filter((r) => r.via).map((r) => (
        <InsideRow key={`${r.resourceId}-${r.via}`} kind={r.resourceType} marks={(a) => r.actions.includes(a) && <MarkIcon mark="yes" />}
          name={<><ResourceLink type={r.resourceType} project={envOf(r.resourceId) ?? p.id} id={r.resourceId}>{r.resourceName}</ResourceLink><span className="text-muted-foreground"> · via {r.via}</span></>} />
      ))}
    </>
  )
}

/** A cell to tick: an empty box, the check once ticked, or the mark of a partial grant inside. */
function TickBox({ label, ticked, mark, onClick }: { label: string; ticked: boolean; mark?: ReactNode; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} aria-label={label}
      className="group/cell inline-flex cursor-pointer rounded-md p-0.5 focus-visible:outline-2 focus-visible:outline-ring">
      {ticked ? <MarkIcon mark="yes" /> : (
        <span className="relative inline-flex size-5 items-center justify-center rounded-md border border-muted-foreground/40 transition-colors group-hover/cell:border-foreground/70 group-hover/cell:bg-accent">
          {mark ? <span className="absolute inset-0 flex items-center justify-center">{mark}</span>
            : <Check className="size-3 opacity-0 transition-opacity group-hover/cell:opacity-40" />}
        </span>
      )}
    </button>
  )
}

/**
 * What an agent can do, from its role, its project permissions and whether it
 * may do what asks to confirm. Fixed columns, so switching the role moves nothing.
 */
export function AgentAccessTable({ role, projects, mayConfirm, onToggle, confirmControl, inside, member }: {
  role: AgentRole
  projects: ProjectAccess[]
  mayConfirm: boolean
  /** Where these actions are allowed: shown in their group's header. */
  confirmControl?: ReactNode
  /** A member's table: its projects alone, nothing that is only an agent's. */
  member?: boolean
  /** Everything in a project, once unfolded; absent, the table only shows. */
  inside?: (project: ProjectAccess, admin: boolean) => ReactNode
  /** Grants or revokes an action; absent, the table only shows. */
  onToggle?: (target: GrantTarget, action: ResourceAction) => void
}) {
  const admin = role === "admin"
  const [open, setOpen] = useState<Set<string>>(new Set())
  const flip = (id: string) => setOpen((s) => { const n = new Set(s); if (!n.delete(id)) n.add(id); return n })
  // What it could do once allowed: the admin role, or deploy, update or delete on something in production.
  const mayDo = (needs: "admin" | ResourceAction) =>
    admin || (needs !== "admin" && projects.some((p) => p.granted.has(needs) || p.via.has(needs) || p.insideProduction.has(needs)))
  const useful = CONFIRMED_ROWS.some((r) => mayDo(r.needs))
  const blanks = (n: number) => Array.from({ length: n }, (_, i) => <td key={i} />)
  const group = (label: string, heads: string[]) => (
    <tr className="bg-muted/20 text-[11px] text-muted-foreground">
      <td className="px-3.5 py-1!">{label}</td>
      {heads.map((h, i) => <td key={i} className="text-center">{h}</td>)}
      {blanks(RESOURCE_ACTIONS.length - heads.length)}
    </tr>
  )
  return (
    <div className="rounded-xl border border-border overflow-hidden bg-card">
      <table aria-label={member ? "What this member can do" : "What this agent can do"} className="w-full table-fixed border-collapse text-[13px] [&_td]:py-1.5! [&_th]:py-2! [&_tr]:hover:bg-transparent!">
        <colgroup><col className="w-[38%]" />{RESOURCE_ACTIONS.map((a) => <col key={a} />)}</colgroup>
        <thead>
          <tr className="bg-muted/20 text-[11.5px] text-muted-foreground">
            <th className="px-3.5 py-2 text-left font-medium">Projects</th>
            {RESOURCE_ACTIONS.map((a) => <th key={a} className="py-2 font-medium">{a}</th>)}
          </tr>
        </thead>
        <tbody className="[&_tr]:border-t [&_tr]:border-border">
          {projects.map((p) => [
            <tr key={p.id}>
              <td className="px-3.5">
                <span className="flex min-w-0 items-center gap-1">
                  {inside && (
                    // Unfolding is the chevron alone: the name beside it opens the project.
                    <button type="button" onClick={() => flip(p.id)} aria-expanded={open.has(p.id)}
                      aria-label={`${open.has(p.id) ? "Hide" : "Show"} what is inside ${p.name}`}
                      className="-ml-1.5 mr-0.5 inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground">
                      {open.has(p.id) ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                    </button>
                  )}
                  <span className="truncate">
                    {inside ? <Link to="/projects/$id" params={{ id: p.id }} className={LINK}>{p.name}</Link> : p.name}{" "}
                    <span className="font-mono text-[11px] text-muted-foreground">{p.slug}</span>
                    {/* The project is its production, and its grants cover its levels too. */}
                    {!!p.levels?.length && <span className="text-[11px] text-muted-foreground"> · all environments</span>}
                  </span>
                </span>
              </td>
              {RESOURCE_ACTIONS.map((a) => {
                const via = p.via.get(a)
                const has = admin || p.granted.has(a) || !!via
                const some = p.inside.filter((r) => r.actions.includes(a)).map((r) => r.resourceName)
                const mark = has ? <MarkIcon mark="yes" /> : some.length ? <MarkIcon mark="part" label={`granted on some of it: ${some.join(", ")}`} /> : <MarkIcon mark="no" />
                return (
                  <td key={a} className="text-center">
                    {onToggle && !admin && !via ? (
                      <TickBox label={`${p.granted.has(a) ? "Revoke" : "Grant"} ${a} on ${p.name}`} ticked={p.granted.has(a)}
                        mark={some.length > 0 ? mark : undefined} onClick={() => onToggle({ type: "project", id: p.id }, a)} />
                    ) : <span title={via ? `Granted via ${via}` : undefined}>{mark}</span>}
                  </td>
                )
              })}
            </tr>,
            ...(open.has(p.id) && inside ? [<Fragment key={`${p.id}-inside`}>{inside(p, admin)}</Fragment>] : []),
          ])}
          {!member && <>
          {group("Workspace", ["view", "change"])}
          {WORKSPACE.map((n) => (
            <tr key={n}><td className="px-3.5 py-1.5">{n}</td>
              <td className="text-center"><MarkIcon mark="yes" /></td>
              <td className="text-center"><MarkIcon mark={admin ? "yes" : "no"} /></td>{blanks(3)}</tr>
          ))}
          <tr><td className="px-3.5 py-1.5">New projects</td><td />
            <td className="text-center"><MarkIcon mark={admin ? "yes" : "no"} /></td>{blanks(3)}</tr>
          {confirmControl ? (
              <tr className="bg-muted/20">
                <td colSpan={RESOURCE_ACTIONS.length + 1} className="px-3.5">
                  <div className="flex items-center gap-3">
                    <span className="flex-1 text-[13px] font-medium">Actions that ask to confirm</span>
                    {(useful || mayConfirm) && confirmControl}
                  </div>
                  <p className="mt-0.5 max-w-[72ch] text-xs text-muted-foreground">
                    {!useful && !mayConfirm
                      ? "Nothing to allow: these need the admin role, or deploy, update or delete on a project in production."
                      : mayConfirm
                      ? "On: this agent does them without a person confirming. The notification channels that follow “Agent did what asks to confirm” are told each time."
                      : "A person confirms these with a code or their password; an agent cannot, so it does them only when this is on. Anyone holding one of its keys could."}
                  </p>
                </td>
              </tr>
          ) : group("Actions that ask to confirm", ["do"])}
          {CONFIRMED_ROWS.map(({ label, needs, holds }) => {
            const may = mayDo(needs)
            return (
              <tr key={label}><td className="px-3.5 py-1.5">
                <Tooltip>
                  <TooltipTrigger render={<span tabIndex={0} className="block w-fit max-w-full truncate cursor-help underline decoration-dotted decoration-muted-foreground/40 underline-offset-4" />}>
                    {label}
                  </TooltipTrigger>
                  <TooltipContent side="top" className="max-w-xs">
                    <ul className="list-disc space-y-0.5 pl-4 text-left">{holds.map((h) => <li key={h}>{h}</li>)}</ul>
                  </TooltipContent>
                </Tooltip>
              </td>
                <td className="text-center"><MarkIcon mark={!may ? "no" : mayConfirm ? "yes" : "ask"} /></td>{blanks(4)}</tr>
            )
          })}
          </>}
        </tbody>
      </table>
      {projects.some((p) => p.levels?.length) && (
        <p className="border-t border-border px-3.5 py-2 text-xs text-muted-foreground">
          A project's row covers all its environments. To give one level only, production or another, tick that level.
        </p>
      )}
      <div className="flex flex-wrap gap-4 border-t border-border px-3.5 py-2.5 text-xs text-muted-foreground">
        {((member ? ["yes", "from", "part", "no"] : ["yes", "from", "part", "no", "ask"]) as Mark[]).map((m) => (
          <span key={m} className="inline-flex items-center gap-1.5"><MarkIcon mark={m} />{MARK_LABEL[m]}</span>
        ))}
      </div>
    </div>
  )
}

/** The workspace's projects, with none granted: what a new agent starts with. */
export function useFreshProjects(orgId: string, token: string): ProjectAccess[] {
  const { data = [] } = useQuery({ queryKey: ["projects", orgId], queryFn: () => projectsApi.list(orgId, token), enabled: !!orgId })
  return data.map((p) => ({ id: p.id, name: p.name, slug: p.slug, granted: new Set(), via: new Map(), inside: [], insideProduction: new Set() }))
}

type AccessProps = { orgId: string; agent: Pick<AgentDTO, "id" | "role" | "may_confirm">; token: string; member?: boolean }

/** A member's page: the same table, with only what a member has. */
export function MemberAccess({ orgId, userId, token }: { orgId: string; userId: string; token: string }) {
  return <AgentAccess orgId={orgId} agent={{ id: userId, role: "member" }} token={token} member />
}

/**
 * An agent's page: what it can do, and whether it may do what asks to confirm,
 * as a draft saved by the page's ConfigSaveBar, which must wrap it.
 */
export function AgentAccess({ orgId, agent, token, member }: AccessProps) {
  const qc = useQueryClient()
  const { data: perms = [], error, isLoadingError, isPending: permsPending } = useQuery({
    queryKey: ["member-permissions", orgId, agent.id],
    queryFn: () => permissionsApi.listForMember(orgId, agent.id, token),
    enabled: !!orgId,
  })
  // A level is a project row of its own, named on its project in the list:
  // what is granted in it is shown under that project, with its name.
  const { data: list = [], isPending: listPending } = useQuery({ queryKey: ["projects", orgId], queryFn: () => projectsApi.list(orgId, token), enabled: !!orgId })
  const levelOf = new Map<string, { root: string; name: string }>()
  list.forEach((p) => p.levels?.forEach((l) => levelOf.set(l.project_id, { root: p.id, name: l.name })))

  // Changes are a draft until Save, as everywhere else in the console.
  const key = (p: { resource_type: string; resource_id: string; action: string }) => `${p.resource_type}|${p.resource_id}|${p.action}`
  const direct = perms.filter((p) => !p.via)
  const saved = { keys: direct.map(key).sort(), mayConfirm: !!agent.may_confirm }
  const draft = useConfigDraft(saved)
  const savedJSON = JSON.stringify(saved)
  const { sync } = draft
  useEffect(() => sync(JSON.parse(savedJSON), (v, b, i) => ({ keys: rebaseKeys(v.keys, b.keys, i.keys), mayConfirm: v.mayConfirm === b.mayConfirm ? i.mayConfirm : v.mayConfirm })), [sync, savedJSON])
  const { keys, mayConfirm } = draft.value
  const perms_ = [
    ...perms.filter((p) => p.via || keys.includes(key(p))),
    ...keys.filter((k) => !direct.some((p) => key(p) === k)).map((k) => {
      const [resource_type, resource_id, action] = k.split("|")
      return { id: k, resource_type, resource_id, action } as ApiPermission
    }),
    // Production alone is something inside its project.
  ].map((p) => p.resource_type === "production" ? { ...p, resource_name: "production", parent_project_id: p.resource_id } : p)
  useConfigSave("Access", draft, async () => {
    try {
      // First: it asks to confirm, and giving up must leave nothing changed.
      if (mayConfirm !== saved.mayConfirm) await agentsApi.update(orgId, agent.id, { may_confirm: mayConfirm }, token)
      for (const k of keys.filter((k) => !saved.keys.includes(k))) {
        const [resource_type, resource_id, action] = k.split("|")
        await permissionsApi.grant(orgId, agent.id, { resource_type, resource_id, action } as PermissionBody, token)
      }
      for (const p of direct.filter((p) => !keys.includes(key(p)))) {
        await permissionsApi.revoke(orgId, agent.id, { resource_type: p.resource_type, resource_id: p.resource_id, action: p.action }, token)
      }
    } finally {
      // A failure half way too: what was given before it is given.
      await Promise.all([
        qc.invalidateQueries({ queryKey: ["member-permissions", orgId, agent.id] }),
        qc.invalidateQueries({ queryKey: ["agents", orgId] }),
        // The Access tabs of the projects and resources it changed list it too.
        qc.invalidateQueries({ queryKey: ["resource-permissions", orgId] }),
      ])
    }
  })
  // Where each resource ticked here is, for a wider tick to find what it covers.
  const envOfTicked = useRef(new Map<string, string>())
  const envOf = (id: string) => envOfTicked.current.get(id) ?? perms.find((g) => g.resource_id === id)?.parent_project_id
  const replaced = useRef(new Map<string, string[]>())
  const within = (project: string, env?: string) => !!env && (env === project || levelOf.get(env)?.root === project)
  const toggle = (target: GrantTarget, action: ResourceAction, env?: string) => {
    if (env) envOfTicked.current.set(target.id, env)
    const k = key({ resource_type: target.type, resource_id: target.id, action })
    // A wider tick replaces the narrower ones of the same action: a project's,
    // what is in it and in its levels; a level's, what is in that level.
    // Production's replaces none: a version before it existed does not read
    // it, and going back to one must leave what was given on its resources.
    const covered = (x: string) => {
      const [type, id, a] = x.split("|")
      if (a !== action || target.type !== "project") return false
      if (type === "production") return id === target.id
      return type === "project" ? levelOf.get(id)?.root === target.id : within(target.id, envOf(id))
    }
    if (keys.includes(k)) {
      // Unticked before it was saved, it gives back what it had replaced.
      const back = saved.keys.includes(k) ? [] : replaced.current.get(k) ?? []
      draft.setValue((d) => ({ ...d, keys: [...new Set([...d.keys.filter((x) => x !== k), ...back])].sort() }))
    } else {
      replaced.current.set(k, keys.filter(covered))
      draft.setValue((d) => ({ ...d, keys: [...d.keys.filter((x) => !covered(x)), k].sort() }))
    }
  }

  const grants = buildProjectGrantMap(perms_.filter((p) => !p.via))
  const vias = buildProjectViaMap(perms_)
  const production = perms_.filter((p) => p.resource_type !== "project" && !levelOf.has(p.parent_project_id ?? ""))
  const inLevels = perms_.flatMap((p) => {
    if (p.resource_type === "project") {
      const l = levelOf.get(p.resource_id)
      return l ? [{ ...p, resource_type: "level" as ResourceType, resource_name: l.name, parent_project_id: l.root }] : []
    }
    const l = levelOf.get(p.parent_project_id ?? "")
    return l ? [{ ...p, resource_name: `${p.resource_name ?? p.resource_id.slice(0, 8)} · ${l.name}`, parent_project_id: l.root }] : []
  })
  const inside = buildOverrideMap([...production, ...inLevels])
  const insideProduction = buildOverrideMap(production)
  const rows = list.map((p) => ({
    id: p.id, name: p.name, slug: p.slug,
    granted: grants.get(p.id) ?? new Set<ResourceAction>(),
    via: vias.get(p.id) ?? new Map<ResourceAction, string>(),
    inside: groupByResource(inside.get(p.id) ?? []),
    insideProduction: new Set((insideProduction.get(p.id) ?? []).map((g) => g.action)),
    levels: [...levelOf].filter(([, l]) => l.root === p.id).map(([id, l]) => ({ id, name: l.name })),
  }))

  if (isLoadingError) return <p role="alert" className="text-sm text-destructive">Could not load this access: {error.message}</p>
  if (permsPending || listPending) return <p className="text-sm text-muted-foreground">Loading…</p>

  return (
    <div className="space-y-7">
      <section>
        <div className="mb-2.5 flex items-baseline justify-between gap-3">
          <h2 className="text-sm font-medium">{member ? "What this member can do" : "What this agent can do"}</h2>
          <p className="text-xs text-muted-foreground">Tick an action on a project, a level or anything inside it. Nothing changes until Save.</p>
        </div>
        <AgentAccessTable role={agent.role} projects={rows} mayConfirm={mayConfirm} member={member}
          onToggle={toggle}
          inside={(p, admin) => <ProjectInside orgId={orgId} token={token} project={p} admin={admin} envOf={envOf}
            edit={{ has: (type, id, a) => keys.includes(key({ resource_type: type, resource_id: id, action: a })), toggle }} />}
          confirmControl={<Switch className="cursor-pointer" aria-label="Can do actions that ask to confirm" checked={mayConfirm}
            onCheckedChange={(v) => draft.setValue((d) => ({ ...d, mayConfirm: Boolean(v) }))} />} />
      </section>
    </div>
  )
}
