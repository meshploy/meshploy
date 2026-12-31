import { useEffect, useRef } from "react"
import { OptionSelect } from "@/components/layout/option-select"
import { createFileRoute, Link, Outlet, useParams, useRouterState, useNavigate } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { Box, Database, Globe, Layers, HardDrive, Variable, Brain, FileCog, Clock, Settings, Home, Plus, ArrowLeft, Loader2, Network, GitPullRequest, ShieldCheck } from "lucide-react"
import { projects as projectsApi, services as servicesApi, toProject } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useIsAdmin, useOrgStore } from "@/store/org-store"
import { Button } from "@/components/ui/button"
import { livePoll } from "@/lib/live-poll"
import { projectMay } from "@/components/projects/use-project-limited"
import { EnvironmentSwitcher, LevelDot } from "@/components/projects/environment-switcher"
import { ProjectBadge } from "@/components/projects/project-badge"
import { EeProjectLinks } from "@/ee"

export const Route = createFileRoute("/_app/projects/$id")({ component: ProjectLayout })

// What a member opens a project for when they were granted things inside it
// and not the project itself: the sections those things are in.
const LIMITED_SECTIONS = ["services", "databases", "stacks", "jobs"]
function ProjectLayout() {
  const { id } = useParams({ from: "/_app/projects/$id" })
  const token = useAuthStore(s => s.token)!
  const orgId = useOrgStore(s => s.currentOrg?.id)
  const isAdmin = useIsAdmin()
  const pathname = useRouterState({ select: s => s.location.pathname })
  const navigate = useNavigate()
  const { data, isPending, error, refetch } = useQuery({ queryKey: ["project", orgId, id], queryFn: () => projectsApi.get(orgId!, id, token), enabled: !!orgId, refetchInterval: livePoll(() => false) })
  const serviceId = pathname.match(/\/services\/([^/]+)/)?.[1]
  const { data: service } = useQuery({ queryKey: ["service", orgId, id, serviceId], queryFn: () => servicesApi.get(orgId!, id, serviceId!, token), enabled: !!orgId && !!serviceId })
  if (isPending) return <div className="console-page flex items-center gap-3 text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" />Loading project…</div>
  if (error || !data) return <div className="console-page space-y-4"><h1>Unable to load project</h1><p className="text-muted-foreground">{error?.message}</p><Button onClick={() => refetch()}>Try again</Button></div>
  const project = toProject(data)
  const may = (a: "create" | "update") => projectMay(data, a)
  const tabs = [
    { segment: "", label: "Overview", icon: Home, count: null },
    { segment: "map", label: "Map", icon: Network, count: null },
    { segment: "services", label: "Services", icon: Box, count: project.servicesCount },
    { segment: "databases", label: "Databases", icon: Database, count: project.databasesCount },
    { segment: "models", label: "Models", icon: Brain, count: project.modelsCount },
    { segment: "stacks", label: "Stacks", icon: Layers, count: project.stacksCount },
    { segment: "routes", label: "Routes", icon: Globe, count: project.routesCount },
    { segment: "volumes", label: "Volumes", icon: HardDrive, count: project.volumesCount },
    { segment: "variables", label: "Variable groups", icon: Variable, count: project.variablesCount },
    { segment: "config-files", label: "Config files", icon: FileCog, count: project.configFilesCount },
    { segment: "jobs", label: "Jobs", icon: Clock, count: project.jobsCount },
    { segment: "access", label: "Access", icon: ShieldCheck, count: null },
    { segment: "settings", label: "Settings", icon: Settings, count: null },
  ].filter(t => !data.limited || t.segment === "" || (LIMITED_SECTIONS.includes(t.segment) && (t.count ?? 0) > 0))
    .filter(t => t.segment !== "settings" || (may("update") && !data.preview_of))
    // Who may do what is an owner's or an admin's to change, and not on a preview: it goes with its pull request.
    .filter(t => t.segment !== "access" || (isAdmin && !data.preview_of))
  let active = pathname.split(`/projects/${id}`)[1]?.split("/").filter(Boolean)[0] ?? ""
  if (service?.type === "database" && active === "services") active = "databases"
  const destination = (segment: string) => `/projects/${id}${segment ? `/${segment}` : "/"}`
  return <div className="project-layout">
    <aside className="project-navigation" aria-label="Project navigation">
      <Link to="/projects" className="flex items-center gap-2 px-2 text-xs text-muted-foreground"><ArrowLeft className="h-3.5 w-3.5" />Projects</Link>
      <div className="project-identity"><p className="flex items-center gap-1.5 font-semibold text-sm">{project.name}<ProjectBadge projectId={project.id} /></p><p className="text-xs text-muted-foreground mt-1 font-mono">{project.slug}</p>{orgId && EeProjectLinks && <EeProjectLinks orgId={orgId} projectId={id} />}{orgId && <EnvironmentSwitcher orgId={orgId} projectId={id} section={active} token={token} />}</div>
      <nav>{tabs.map(t => <Link key={t.segment} to={destination(t.segment)} activeOptions={{ exact: true }} className={active === t.segment ? "active" : ""} aria-current={active === t.segment ? "page" : undefined}><t.icon className="h-4 w-4" />{t.label}{t.count != null && <span className="project-count">{t.count}</span>}</Link>)}</nav>
      {may("create") && !data.preview_of && <Button className="w-full mt-6 gap-2" variant="outline" render={<Link to="/projects/$id/new" params={{ id }} search={{ type: "service" }} />}><Plus className="h-4 w-4" />New resource</Button>}
    </aside>
    <div className="project-content">
      {/* On a phone the sidebar is gone, so the level switcher sits beside the section picker. */}
      <div className="project-mobile-navigation"><div className="flex flex-col gap-2 min-[480px]:flex-row min-[480px]:items-stretch">{orgId && <div className="min-[480px]:w-[38%] min-[480px]:min-w-[120px] min-[480px]:shrink-0"><EnvironmentSwitcher orgId={orgId} projectId={id} section={active} token={token} className="mt-0 h-full text-sm" /></div>}<OptionSelect label="Project section" value={active} onChange={value => navigate({ to: destination(value) })} className="w-full min-w-0 flex-1" options={[...tabs.map(t => ({value: t.segment,label: `${project.name} / ${t.label}${t.count != null ? ` (${t.count})` : ""}`})),...(may("create") && !data.preview_of ? [{value:"new",label:"New resource"}] : [])]} /></div></div>
      {/* A level looks like its project on every tab, so say which one this is. */}
      {data.preview_of && <PreviewBanner projectId={data.parent_project_id!} name={data.env_name ?? ""} />}
      {data.parent_project_id && !data.preview_of && <LevelBanner orgId={orgId!} projectId={id} name={data.env_name ?? ""} token={token} />}
      <Outlet />
    </div>
  </div>
}

/** Says that this is a pull request's preview, and that nothing in it is kept. */
function PreviewBanner({ projectId, name }: { projectId: string; name: string }) {
  // Opened from a list further down the project's page, whose scroll it would keep.
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => { ref.current?.closest(".console-route")?.scrollTo(0, 0) }, [name])
  return <div ref={ref} role="status" className="flex items-start gap-2 border-b border-sky-500/25 bg-sky-500/[0.06] px-4 py-2.5 text-xs md:px-[30px] leading-relaxed text-sky-300/90">
    <GitPullRequest className="mt-[3px] h-3.5 w-3.5 shrink-0" />
    <span>
      You are in <strong className="font-semibold">{name}</strong>, a pull request&apos;s preview. It is deleted when the pull request closes, and anything you change here goes with it.{" "}
      <Link to="/projects/$id" params={{ id: projectId }} className="underline underline-offset-2">Back to the project</Link>
    </span>
  </div>
}

/**
 * Says which level this is, since a level looks like its project on every tab,
 * and, when it has no database of its own, whose it uses: its services write
 * to that level's data, which is the one thing about a level that is not
 * contained in it.
 */
function LevelBanner({ orgId, projectId, name, token }: { orgId: string; projectId: string; name: string; token: string }) {
  const { data: levels = [] } = useQuery({
    queryKey: ["environments", orgId, projectId],
    queryFn: () => projectsApi.environments(orgId, projectId, token),
  })
  const here = levels.find(l => l.project_id === projectId)
  const borrowed = here && here.databases_count === 0
    ? levels.filter(l => l.level < here.level && l.databases_count > 0).sort((a, b) => b.level - a.level)[0]
    : undefined
  // A strip across the content, like the demo bar above it: pages pad
  // themselves differently, so a boxed banner lines up with none of them.
  return <div role="status" className="flex items-start gap-2 border-b border-amber-500/25 bg-amber-500/[0.06] px-4 py-2.5 text-xs md:px-[30px] leading-relaxed text-amber-300/90">
    <span className="mt-[5px]"><LevelDot production={false} /></span>
    <span>
      You are in <strong className="font-semibold">{name}</strong>. What you change here stays in {name}; production is not touched.
      {borrowed && <> {name} has no database of its own, so it uses <strong className="font-semibold">{borrowed.name}</strong>&apos;s: writes here change {borrowed.name}&apos;s data.</>}
    </span>
  </div>
}
