import { useQueries, useQuery } from "@tanstack/react-query"
import { Check, ChevronDown, ChevronRight, Minus } from "lucide-react"
import { Fragment, useRef, useState, type ReactNode } from "react"
import { Link } from "@tanstack/react-router"
import { buildOverrideMap, buildProjectGrantMap, buildProjectViaMap, groupByResource } from "@/components/permissions/grants"
import { useGrantsDraft } from "@/components/permissions/use-grants-draft"
import {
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
  type GridRule,
  type PermissionBody,
} from "@/lib/api"
import { cn } from "@/lib/utils"

type Mark = "yes" | "from" | "part" | "no"

const MARK_LABEL: Record<Mark, string> = {
  yes: "allowed",
  no: "not allowed",
  part: "granted on some of it",
  from: "from above, changed there",
}

/** A box, ticked, partly ticked or empty; a check without its box is given from above and cannot be clicked here. */
function MarkIcon({ mark, label }: { mark: Mark; label?: string }) {
  const Icon = mark === "part" ? Minus : Check
  const text = label ?? MARK_LABEL[mark]
  return (
    <span role="img" aria-label={text} title={text}
      className={cn("inline-flex size-[18px] items-center justify-center rounded-[5px] align-middle",
        (mark === "yes" || mark === "part") && "bg-emerald-400 text-background",
        mark === "from" && "text-emerald-400",
        mark === "no" && "border-[1.5px] border-muted-foreground/60 text-transparent group-hover/cell:border-foreground")}>
      <Icon className="size-3" strokeWidth={3} />
    </span>
  )
}

type Fact = { name: string; detail?: string; answer: string; tone?: "yes" | "below"; note?: string }

/** What follows from the role and the grants, said in words: one line each. */
function Facts({ title, description, facts }: { title: string; description: string; facts: Fact[] }) {
  return (
    <section>
      <h2 className="text-sm font-medium">{title}</h2>
      <p className="mb-2.5 text-xs text-muted-foreground">{description}</p>
      <ul aria-label={title} className="divide-y divide-border rounded-xl border border-border bg-card text-[13px]">
        {facts.map((f) => (
          <li key={f.name} className="flex items-center justify-between gap-4 px-3.5 py-2.5">
            <div className="min-w-0">{f.name}{f.detail && <p className="text-xs text-muted-foreground">{f.detail}</p>}</div>
            <div className="max-w-[52%] shrink-0 text-right">
              <span className={cn(f.tone ? "font-medium" : "text-muted-foreground", f.tone === "yes" && "text-emerald-400", f.tone === "below" && "text-amber-400")}>{f.answer}</span>
              {f.note && <p className="text-xs text-muted-foreground">{f.note}</p>}
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}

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
  /** Actions granted on one of its levels below production, or on something in one. */
  insideLevels: Set<ResourceAction>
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
      <td className="pl-9 pr-3.5"><span className="block truncate">{name} <span className="text-muted-foreground">{kind}</span></span></td>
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
  const alone = <span className="font-normal max-sm:hidden"> · this environment only</span>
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
        <InsideRow key={`${r.resourceId}-${r.via}`} kind={r.resourceType} marks={(a) => r.actions.includes(a) && <MarkIcon mark="from" label="allowed" />}
          name={<><ResourceLink type={r.resourceType} project={envOf(r.resourceId) ?? p.id} id={r.resourceId}>{r.resourceName}</ResourceLink><span className="text-muted-foreground"> · via {r.via}</span></>} />
      ))}
    </>
  )
}

/** A cell to tick; part names what is granted inside when the whole is not. */
function TickBox({ label, ticked, part, onClick }: { label: string; ticked: boolean; part?: string; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} aria-label={label}
      className="group/cell inline-flex cursor-pointer rounded-md p-1 hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring">
      <MarkIcon mark={ticked ? "yes" : part ? "part" : "no"} label={ticked ? undefined : part} />
    </button>
  )
}

/**
 * What an agent can do, from its role, its project permissions and the server's
 * grid: a table for the projects, words for the rest. Fixed columns, so
 * switching the role moves nothing.
 */
export function AgentAccessTable({ role, projects, token, onToggle, inside, member }: {
  role: AgentRole
  projects: ProjectAccess[]
  token: string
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
  const { data: grid = [] } = useQuery({ queryKey: ["access-grid"], queryFn: () => permissionsApi.grid(token), enabled: !member })
  // The rest is a person's alone, whatever the agent was given: named in one line.
  const agentRules = grid.filter((r) => r.agent)
  const personOnly = grid.filter((r) => !r.agent)
  const ruleFact = (r: GridRule): Fact => {
    const fact = { name: r.label, detail: r.holds.join(". ") }
    const needs = r.needs as ResourceAction
    if (!admin && r.needs === "admin") return { ...fact, answer: "No, admin agents only" }
    if (!admin && !projects.some((p) => p.granted.has(needs) || p.via.has(needs) || p.insideLevels.has(needs))) return { ...fact, answer: `No, needs “${needs}” outside production` }
    const note = r.app ? undefined : "With a key, not from a connected app"
    if (r.confirm !== "in_production") return { ...fact, note, tone: "yes", answer: "Yes" }
    return { ...fact, note, tone: "below", answer: admin ? "Everywhere but production" : `Where it can ${needs}, except production` }
  }
  // Two projects of one name are told apart by their slug.
  const twin = (p: ProjectAccess) => projects.some((o) => o.id !== p.id && o.name === p.name)
  const nameOf = (p: ProjectAccess) => twin(p) ? `${p.name} ${p.slug}` : p.name
  const workspace = (name: string, may: string, else_ = "Can see only"): Fact => admin ? { name, answer: may, tone: "yes" } : { name, answer: else_ }
  return (
    <div className="space-y-7">
      <section>
        <h2 className="text-sm font-medium">Access to projects</h2>
        <p className="mb-2.5 text-xs text-muted-foreground">
          {admin ? "An admin agent can do everything in every project, except what is marked under Sensitive actions."
            : onToggle ? `Tick what ${member ? "they" : "it"} can do. A tick on a project counts for everything inside it. Nothing changes until Save.`
            : "None to start with: projects are given on its page."}
        </p>
        <div className="overflow-hidden rounded-xl border border-border bg-card">
          <table aria-label={member ? "What this member can do" : "What this agent can do"} className="w-full table-fixed border-collapse text-[13px] [&_td]:py-1.5! [&_th]:py-2! [&_tr]:hover:bg-transparent!">
            <colgroup><col className="w-[38%]" />{RESOURCE_ACTIONS.map((a) => <col key={a} />)}</colgroup>
            <thead>
              <tr className="bg-muted/20 text-[11.5px] text-muted-foreground">
                <th className="px-3.5 py-2 text-left font-medium">Projects</th>
                {RESOURCE_ACTIONS.map((a) => <th key={a} className="px-0! py-2 font-medium capitalize">{a}</th>)}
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
                          aria-label={`${open.has(p.id) ? "Hide" : "Show"} what is inside ${nameOf(p)}`}
                          className="-ml-1.5 mr-0.5 inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground">
                          {open.has(p.id) ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                        </button>
                      )}
                      <span className="truncate">
                        {inside ? <Link to="/projects/$id" params={{ id: p.id }} className={LINK}>{p.name}</Link> : p.name}
                        {twin(p) && <span className="font-mono text-[11px] text-muted-foreground"> {p.slug}</span>}
                        {/* The project is its production, and its grants cover its levels too. */}
                        {!!p.levels?.length && <span className="text-[11px] text-muted-foreground max-sm:hidden"> · all environments</span>}
                      </span>
                    </span>
                  </td>
                  {RESOURCE_ACTIONS.map((a) => {
                    const via = p.via.get(a)
                    const has = admin || p.granted.has(a) || !!via
                    const some = p.inside.filter((r) => r.actions.includes(a)).map((r) => r.resourceName)
                    const part = some.length ? `granted on some of it: ${some.join(", ")}` : undefined
                    return (
                      <td key={a} className="text-center">
                        {onToggle && !admin && !via ? (
                          <TickBox label={`${p.granted.has(a) ? "Revoke" : "Grant"} ${a} on ${nameOf(p)}`} ticked={p.granted.has(a)}
                            part={part} onClick={() => onToggle({ type: "project", id: p.id }, a)} />
                        ) : has ? <MarkIcon mark="from" label={via ? `allowed, via ${via}` : "allowed, from its role"} /> : <MarkIcon mark={part ? "part" : "no"} label={part} />}
                      </td>
                    )
                  })}
                </tr>,
                ...(open.has(p.id) && inside ? [<Fragment key={`${p.id}-inside`}>{inside(p, admin)}</Fragment>] : []),
              ])}
            </tbody>
          </table>
        </div>
      </section>
      {!member && <>
        {agentRules.length > 0 && <Facts title="Sensitive actions" facts={agentRules.map(ruleFact)}
          description={`They follow from ${admin ? "its admin role" : "the project access above"}. In production, only a person can touch data, backups or a terminal.`} />}
        <div>
          <Facts title="The rest of the workspace" description={`Set by its role, ${role}.`} facts={[
            workspace("Nodes and domains", "Can see and change"),
            workspace("Integrations and notifications", "Can see and change"),
            workspace("Members and agents", "Can see, and take access away"),
            workspace("New projects", "Can create", "Cannot create"),
          ]} />
          {personOnly.length > 0 && <p className="mt-2.5 text-xs text-muted-foreground">Only a person can: {personOnly.map((r) => r.label.toLowerCase()).join("; ")}.</p>}
        </div>
      </>}
    </div>
  )
}

/** The workspace's projects, with none granted: what a new agent starts with. */
export function useFreshProjects(orgId: string, token: string): ProjectAccess[] {
  const { data = [] } = useQuery({ queryKey: ["projects", orgId], queryFn: () => projectsApi.list(orgId, token), enabled: !!orgId })
  return data.map((p) => ({ id: p.id, name: p.name, slug: p.slug, granted: new Set(), via: new Map(), inside: [], insideLevels: new Set() }))
}

type AccessProps = { orgId: string; agent: Pick<AgentDTO, "id" | "role">; token: string; member?: boolean }

/** A member's page: the same table, with only what a member has. */
export function MemberAccess({ orgId, userId, token }: { orgId: string; userId: string; token: string }) {
  return <AgentAccess orgId={orgId} agent={{ id: userId, role: "member" }} token={token} member />
}

/**
 * An agent's page: what it can do, as a draft saved by the page's
 * ConfigSaveBar, which must wrap it.
 */
export function AgentAccess({ orgId, agent, token, member }: AccessProps) {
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

  const key = (p: { resource_type: string; resource_id: string; action: string }) => `${p.resource_type}|${p.resource_id}|${p.action}`
  const direct = perms.filter((p) => !p.via)
  const saved = direct.map(key).sort()
  const draft = useGrantsDraft("Access", saved, {
    orgId, token,
    grantOf: (k) => {
      const [resource_type, resource_id, action] = k.split("|")
      return [agent.id, { resource_type, resource_id, action } as PermissionBody]
    },
    // The Access tabs of the projects and resources it changed list it too.
    refresh: [["member-permissions", orgId, agent.id], ["agents", orgId], ["resource-permissions", orgId]],
  })
  const keys = draft.value
  const perms_ = [
    ...perms.filter((p) => p.via || keys.includes(key(p))),
    ...keys.filter((k) => !direct.some((p) => key(p) === k)).map((k) => {
      const [resource_type, resource_id, action] = k.split("|")
      return { id: k, resource_type, resource_id, action } as ApiPermission
    }),
    // Production alone is something inside its project.
  ].map((p) => p.resource_type === "production" ? { ...p, resource_name: "production", parent_project_id: p.resource_id } : p)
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
      const back = saved.includes(k) ? [] : replaced.current.get(k) ?? []
      draft.setValue((d) => [...new Set([...d.filter((x) => x !== k), ...back])].sort())
    } else {
      replaced.current.set(k, keys.filter(covered))
      draft.setValue((d) => [...d.filter((x) => !covered(x)), k].sort())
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
  const insideLevels = buildOverrideMap(inLevels)
  const rows = list.map((p) => ({
    id: p.id, name: p.name, slug: p.slug,
    granted: grants.get(p.id) ?? new Set<ResourceAction>(),
    via: vias.get(p.id) ?? new Map<ResourceAction, string>(),
    inside: groupByResource(inside.get(p.id) ?? []),
    insideLevels: new Set((insideLevels.get(p.id) ?? []).map((g) => g.action)),
    levels: [...levelOf].filter(([, l]) => l.root === p.id).map(([id, l]) => ({ id, name: l.name })),
  }))

  if (isLoadingError) return <p role="alert" className="text-sm text-destructive">Could not load this access: {error.message}</p>
  if (permsPending || listPending) return <p className="text-sm text-muted-foreground">Loading…</p>

  return (
    <AgentAccessTable role={agent.role} projects={rows} token={token} member={member}
      onToggle={toggle}
      inside={(p, admin) => <ProjectInside orgId={orgId} token={token} project={p} admin={admin} envOf={envOf}
        edit={{ has: (type, id, a) => keys.includes(key({ resource_type: type, resource_id: id, action: a })), toggle }} />} />
  )
}
