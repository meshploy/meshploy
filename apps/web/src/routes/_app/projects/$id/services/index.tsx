import { NotLatestTag } from "@/components/services/not-latest-tag"
import { KeepImagesOffer } from "@/components/services/keep-images-offer"
import { ResourceSearch } from "@/components/layout/resource-search"
import { useResourceSearch } from "@/components/layout/use-resource-search"
import { createFileRoute, useNavigate, useParams } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { Loader2, Plus, Server } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { services as servicesApi, type ApiService } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useProjectCan } from "@/components/projects/use-project-limited"
import { useOrgStore } from "@/store/org-store"
import { formatRelativeTime } from "@/lib/utils"
import { StackPill } from "@/components/stacks/stack-pill"
import { useStackNames } from "@/components/stacks/use-stack-names"
import type { ServiceStatus } from "@/types"
import { HelpButton } from "@/help/help-button"
import { TroubleTag } from "@/components/services/trouble"
import { projects as projectsHealthApi, type ApiTrouble } from "@/lib/api"
import { livePoll } from "@/lib/live-poll"

function ServiceCard({ svc, onClick, stackNames, orgId, projectId, trouble }: {
  svc: ApiService
  trouble?: ApiTrouble
  onClick: () => void
  stackNames: Map<string, string>
  orgId: string | undefined
  projectId: string | undefined
}) {
  const statusStyle = STATUS_STYLES[svc.status] ?? STATUS_STYLES.stopped
  return (
    <div
      role="link"
      tabIndex={0}
      onKeyDown={e => { if (e.target === e.currentTarget && e.key === "Enter") onClick() }}
      onClick={onClick}
      className="listing-surface interactive-surface flex flex-col gap-3 rounded-lg border border-border/60 bg-card p-5 hover:border-primary/40 hover:bg-secondary/40 transition-all cursor-pointer"
    >
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2.5">
          <div className="accent-icon-tile shrink-0">
            <Server className="h-3.5 w-3.5 text-muted-foreground" />
          </div>
          <div>
            <div className="flex items-center gap-1.5">
              <p className="text-sm font-semibold text-foreground leading-tight">{svc.name}</p>
              <StackPill stackId={svc.stack_id} stackNames={stackNames} orgId={orgId} projectId={projectId} />
            </div>
            <p className="text-[11px] text-muted-foreground">port :{(svc.ports?.find((p) => p.is_primary) ?? svc.ports?.[0])?.port ?? "—"} · ×{svc.replicas}</p>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {trouble && <TroubleTag trouble={trouble} />}
          <NotLatestTag service={svc} />
          <Badge className={`text-[11px] px-1.5 py-0 h-4.5 border shrink-0 ${statusStyle}`}>
            {svc.status}
          </Badge>
        </div>
      </div>

      <div className="border-t border-border/40 pt-3 grid grid-cols-2 gap-x-4 gap-y-1.5">
        <div>
          <p className="text-[11px] font-medium text-muted-foreground/60 uppercase tracking-wider mb-0.5">Image</p>
          <code className="text-[11px] font-mono text-muted-foreground truncate block">
            {svc.image || "—"}
          </code>
        </div>
        <div>
          <p className="text-[11px] font-medium text-muted-foreground/60 uppercase tracking-wider mb-0.5">Updated</p>
          <p className="text-[11px] text-muted-foreground">{formatRelativeTime(new Date(svc.updated_at))}</p>
        </div>
      </div>
    </div>
  )
}

export const Route = createFileRoute("/_app/projects/$id/services/")({
  component: ServicesTab,
})

const STATUS_STYLES: Record<ServiceStatus, string> = {
  running:   "bg-emerald-500/10 text-emerald-400 border-emerald-500/20",
  deploying: "bg-amber-500/10 text-amber-400 border-amber-500/20",
  failed:    "bg-destructive/10 text-destructive border-destructive/20",
  stopped:   "bg-muted text-muted-foreground border-border",
  completed: "bg-sky-500/10 text-sky-400 border-sky-500/20",
}

function ServicesTab() {
  const { search, setSearch, matches } = useResourceSearch()
  const { id: projectId } = useParams({ from: "/_app/projects/$id/services/" })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  // Creating here needs create on the project.
  const may = useProjectCan(orgId, projectId, token)
  const stackNames = useStackNames(orgId, projectId)
  const navigate = useNavigate()

  const ACTIVE_SERVICE_STATUSES = new Set(["deploying"])

  const { data: allServices = [], isLoading, isError, error, refetch } = useQuery({
    queryKey: ["services", orgId, projectId],
    queryFn: () => servicesApi.list(orgId!, projectId, token),
    enabled: !!orgId,
    refetchInterval: livePoll<ApiService[]>((d) => d.some((s) => ACTIVE_SERVICE_STATUSES.has(s.status))),
  })

  const serviceList = allServices.filter((s) => s.type === "application")
  // Which of them keep dying, and why.
  const { data: health } = useQuery({
    queryKey: ["project-health", orgId, projectId],
    queryFn: () => projectsHealthApi.health(orgId!, projectId, token),
    enabled: !!orgId,
    refetchInterval: 15_000,
  })

  return (
    <div className="console-page p-6 space-y-4">
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <h1 className="flex items-center gap-2" aria-labelledby="page-title"><span id="page-title">Services</span><HelpButton topic="services" label="How services work" /></h1>
          {isLoading && <Loader2 className="h-3 w-3 animate-spin text-muted-foreground" />}
          {!isLoading && (
            <span className="text-xs text-muted-foreground">{serviceList.length}</span>
          )}
        </div>
        {may("create") && (
          <Button
            size="sm"
            className="gap-1.5"
            onClick={() => navigate({ to: "/projects/$id/new", params: { id: projectId }, search: { type: "service" } })}
          >
            <Plus className="h-3.5 w-3.5" />
            New Service
          </Button>
        )}
      </div>

      {isError && <div role="alert" className="flex flex-wrap items-center gap-3 rounded-xl border border-destructive/40 p-4"><p className="text-sm text-destructive">{error.message}</p><Button variant="outline" onClick={() => refetch()}>Try again</Button></div>}
      {orgId && <KeepImagesOffer orgId={orgId} projectId={projectId} token={token} />}
      <ResourceSearch value={search} onChange={setSearch} count={serviceList.length} label="services" empty={serviceList.length > 0 && !serviceList.some(matches)} />
      {isLoading ? (
        <div className="flex items-center justify-center h-40">
          <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
        </div>
      ) : serviceList.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border/60 py-14 flex flex-col items-center gap-3">
          <Server className="h-7 w-7 text-muted-foreground/40" />
          <div className="text-center">
            <p className="text-sm text-muted-foreground">No services yet</p>
            <p className="text-xs text-muted-foreground/60 mt-0.5">Deploy your first service to get started</p>
          </div>
          {may("create") && (
            <Button
              size="sm"
              className="gap-1.5 mt-1"
              onClick={() => navigate({ to: "/projects/$id/new", params: { id: projectId }, search: { type: "service" } })}
            >
              <Plus className="h-3.5 w-3.5" />
              New Service
            </Button>
          )}
        </div>
      ) : (
        <div className="grid gap-3 md:grid-cols-2">
          {serviceList.filter(matches).map((svc) => (
            <ServiceCard
              key={svc.id}
              svc={svc}
              trouble={health?.services[svc.id]}
              stackNames={stackNames}
              orgId={orgId}
              projectId={projectId}
              onClick={() => navigate({ to: "/projects/$id/services/$serviceId", params: { id: projectId, serviceId: svc.id } })}
            />
          ))}
        </div>
      )}
    </div>
  )
}
