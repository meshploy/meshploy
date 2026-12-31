import { NotLatestTag } from "@/components/services/not-latest-tag"
import { useEffect, useRef } from "react"
import { StatusPill } from "@/components/layout/resource-workbench"
import { createFileRoute, Link, Outlet, useParams, useNavigate } from "@tanstack/react-router"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Box, ChevronDown, Database, ExternalLink, Globe, Loader2, Play, Rocket, ServerCrash, Square, Terminal } from "lucide-react"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Button } from "@/components/ui/button"
import { services as servicesApi, deployments, stacks as stacksApi, routes as routesApi, projects as projectsApi, buildConfigs } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { DetailPageHeader, tabLinkCls } from "@/components/layout/detail-page-header"
import { useIsAdmin } from "@/store/org-store"
import { livePoll } from "@/lib/live-poll"
import { OriginStrip } from "@/components/services/deployment-origin"
import { TroubleBanner } from "@/components/services/trouble"
import { HintsPanel } from "@/components/services/hints"
import { MemoryNotes } from "@/components/services/memory-notes"
import { useMemoryNotes } from "@/components/services/use-memory-notes"
import { useDeployGuard } from "@/components/services/deploy-guard"

export const Route = createFileRoute("/_app/projects/$id/services/$serviceId")({
  component: ServiceLayout,
})

const APP_TABS = [
  { label: "Overview",    to: "/projects/$id/services/$serviceId/overview"    },
  { label: "Deployments", to: "/projects/$id/services/$serviceId/deployments" },
  { label: "Configuration", to: "/projects/$id/services/$serviceId/config"    },
  { label: "Pods",        to: "/projects/$id/services/$serviceId/pods"        },
  { label: "Logs",        to: "/projects/$id/services/$serviceId/logs"        },
  { label: "Settings",    to: "/projects/$id/services/$serviceId/settings"    },
]

const DB_TABS = [
  { label: "Overview",    to: "/projects/$id/services/$serviceId/overview"    },
  { label: "Deployments", to: "/projects/$id/services/$serviceId/deployments" },
  { label: "Configuration", to: "/projects/$id/services/$serviceId/config"    },
  { label: "Pods",        to: "/projects/$id/services/$serviceId/pods"        },
  { label: "Backups",     to: "/projects/$id/services/$serviceId/backups"     },
  { label: "Logs",        to: "/projects/$id/services/$serviceId/logs"        },
  { label: "Settings",    to: "/projects/$id/services/$serviceId/settings"    },
]


function ServiceLayout() {
  const { id: projectId, serviceId } = useParams({ from: "/_app/projects/$id/services/$serviceId" })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const isAdmin = useIsAdmin()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const deployMutation = useMutation({ mutationFn: () => deployments.trigger(orgId!, projectId, serviceId, token), onSuccess: (deployment) => { queryClient.invalidateQueries({ queryKey: ["board", orgId] }); queryClient.invalidateQueries({ queryKey: ["deployments", orgId, projectId, serviceId] }); queryClient.invalidateQueries({ queryKey: ["service", orgId, projectId, serviceId] }); navigate({ to: "/projects/$id/services/$serviceId/deployments/$deploymentId", params: { id: projectId, serviceId, deploymentId: deployment.id } }) } })

  const queryKey = ["service", orgId, projectId, serviceId]
  const deployGuard = useDeployGuard({
    orgId, projectId, serviceId, token,
    build: () => deployMutation.mutate(),
    onRedeployed: (deployment) => navigate({ to: "/projects/$id/services/$serviceId/deployments/$deploymentId", params: { id: projectId, serviceId, deploymentId: deployment.id } }),
  })

  const { data: service, isLoading, isError } = useQuery({
    queryKey,
    queryFn: () => servicesApi.get(orgId!, projectId, serviceId, token),
    enabled: !!orgId,
    refetchInterval: livePoll<{ status: string }>((d) => d.status === "deploying"),
  })

  // A deploy that finishes changes what the environments board shows: its
  // image, and whether it was built here.
  const lastStatus = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (lastStatus.current === "deploying" && service?.status !== "deploying") {
      queryClient.invalidateQueries({ queryKey: ["board", orgId] })
    }
    lastStatus.current = service?.status
  }, [service?.status, orgId, queryClient])

  // Named so the subtitle can link to it: "Managed by a stack" is a dead end
  // when the stack is one click away.
  // What the caller may do here, as the server checks it; an older API that
  // does not say leaves everything offered, as before.
  const may = (a: "deploy" | "update" | "delete") => !service?.can || service.can.includes(a)

  // Someone given only this service may not open its stack: then it is named,
  // not linked.
  const { data: stack } = useQuery({
    queryKey: ["stack", orgId, projectId, service?.stack_id],
    queryFn: () => stacksApi.get(orgId!, projectId, service!.stack_id!, token),
    enabled: !!orgId && !!service?.stack_id,
    retry: false,
  })

  // What runs here now, and where it came from: a branch built here, or an
  // image moved in from another level. Shares the overview's query.
  const { data: history } = useQuery({
    queryKey: ["deployments", orgId, projectId, serviceId],
    queryFn: () => deployments.list(orgId!, projectId, serviceId, token),
    enabled: !!orgId,
  })
  const current = history?.find((d) => d.status === "success")

  // The repository it builds from, linked from the strip. Shares the
  // configuration page's query; a database has no build.
  const { data: buildConfig } = useQuery({
    queryKey: ["build-config", orgId, projectId, serviceId],
    queryFn: () => buildConfigs.get(orgId!, projectId, serviceId, token),
    enabled: !!orgId && !!service && service.type !== "database",
    retry: false,
  })
  // A deploy is under way only while one is queued, building or rolling out.
  // The service's own status is not the test: it also reads deploying while
  // no pod is ready, which is when a redeploy is most needed.
  const deployInFlight = history?.some((d) => ["pending", "building", "deploying"].includes(d.status)) ?? false

  // Whether its pods are staying up, and if not, why. Polled: a crash loop
  // shows up after the deploy that started it.
  const { data: health } = useQuery({
    queryKey: ["project-health", orgId, projectId],
    queryFn: () => projectsApi.health(orgId!, projectId, token),
    enabled: !!orgId,
    refetchInterval: 15_000,
  })
  const trouble = health?.services[serviceId]
  const hints = health?.hints?.[serviceId] ?? []
  const memoryNotes = useMemoryNotes(service, orgId, projectId)

  // The addresses a browser can open: the service's routes, internal ones
  // aside. Shares the overview's query.
  const { data: projectRoutes } = useQuery({
    queryKey: ["routes", orgId, projectId],
    queryFn: () => routesApi.list(orgId!, projectId, token),
    enabled: !!orgId,
  })
  const addresses = (projectRoutes ?? []).filter((r) => r.zone !== "internal" && r.targets.some((t) => t.service_id === serviceId))

  const startMutation = useMutation({
    mutationFn: () => servicesApi.start(orgId!, projectId, serviceId, token),
    onSuccess: () => queryClient.invalidateQueries({ queryKey }),
  })

  const stopMutation = useMutation({
    mutationFn: () => servicesApi.stop(orgId!, projectId, serviceId, token),
    onSuccess: () => queryClient.invalidateQueries({ queryKey }),
  })

  if (isLoading) {
    return (
      <div className="flex items-center justify-center h-32">
        <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
      </div>
    )
  }

  if (isError || !service) {
    return (
      <div className="flex flex-col items-center justify-center h-32 gap-2 text-muted-foreground">
        <ServerCrash className="h-6 w-6 text-destructive/60" />
        <p className="text-xs">Service not found</p>
      </div>
    )
  }

  return (
    <div className="flex flex-col min-h-full">
      <DetailPageHeader
        backTo={service.type === "database" ? "/projects/$id/databases" : "/projects/$id/services"}
        backLabel={service.type === "database" ? "Back to databases" : "Back to services"}
        backParams={{ id: projectId }}
        icon={service.type === "database"
          ? <Database className="h-4 w-4 text-muted-foreground" />
          : <Box className="h-4 w-4 text-muted-foreground" />
        }
        name={service.name}
        subtitle={
          service.type === "database"
            ? "Database · Persistent data service"
            : service.stack_id
              ? <>
                  Application ·{" "}
                  {stack ? (
                    <Link
                      to="/projects/$id/stacks/$stackId"
                      params={{ id: projectId, stackId: service.stack_id }}
                      className="text-primary hover:text-primary/80 transition-colors"
                    >
                      Managed by {stack.name}
                    </Link>
                  ) : `Managed by ${service.stack_name || "a stack"}`}
                </>
              : "Application · Standalone service"
        }
        badge={<><StatusPill status={service.status} /><NotLatestTag service={service} /></>}
        help={service.type === "database" ? { topic: "databases", label: "How databases work" } : { topic: "services", label: "How services and builds work" }}
        highlight={
          (trouble || current || hints.length > 0 || memoryNotes.length > 0) && (
            <>
              {trouble && <TroubleBanner trouble={trouble} projectId={projectId} serviceId={serviceId} />}
              {orgId && <HintsPanel hints={hints} service={service} orgId={orgId} projectId={projectId} />}
              <MemoryNotes notes={memoryNotes} />
              {current && <OriginStrip origin={current} image={current.image} repoUrl={buildConfig?.repo_url} />}
            </>
          )
        }
        actions={
          <>
            {may("deploy") && (service.status === "stopped" || service.status === "failed") && !!service.image && !!service.deployed_at && (
              <Button size="sm" variant="outline" className="gap-1.5 h-7 text-xs"
                onClick={() => startMutation.mutate()} disabled={startMutation.isPending}>
                {startMutation.isPending ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />}
                Start
              </Button>
            )}
            {may("deploy") && (service.status === "running" || service.status === "deploying") && (
              <Button size="sm" variant="outline" className="gap-1.5 h-7 text-xs"
                onClick={() => stopMutation.mutate()} disabled={stopMutation.isPending}>
                {stopMutation.isPending ? <Loader2 className="h-3 w-3 animate-spin" /> : <Square className="h-3 w-3" />}
                Stop
              </Button>
            )}
            {service.type !== "database" && projectRoutes && (
              addresses.length === 0 ? (
                service.can_route !== false && <Button variant="outline" size="sm" render={<Link to="/projects/$id/new" params={{ id: projectId }} search={{ type: "route", service: serviceId }} />}><Globe className="size-4" />Add route</Button>
              ) : addresses.length === 1 ? (
                <Button variant="outline" size="sm" render={<a href={`https://${addresses[0].hostname}`} target="_blank" rel="noopener noreferrer" title={addresses[0].hostname} />}><ExternalLink className="size-4" />Open</Button>
              ) : (
                <DropdownMenu>
                  <DropdownMenuTrigger render={<Button variant="outline" size="sm" />}><ExternalLink className="size-4" />Open<ChevronDown className="size-3.5" /></DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-auto min-w-[240px] max-w-[min(28rem,calc(100vw-2rem))]">
                    {addresses.map((r) => (
                      <DropdownMenuItem key={r.id} title={r.hostname} className="px-2.5" render={<a href={`https://${r.hostname}`} target="_blank" rel="noopener noreferrer" />}><span className="truncate">{r.hostname}</span></DropdownMenuItem>
                    ))}
                  </DropdownMenuContent>
                </DropdownMenu>
              )
            )}
            <Button variant="outline" size="sm" render={<Link to="/projects/$id/services/$serviceId/logs" params={{ id: projectId, serviceId }} />}><Terminal className="size-4" />Logs</Button>
            {may("deploy") && <Button size="sm" onClick={deployGuard.request} disabled={deployMutation.isPending || deployInFlight}><Rocket className="size-4" />Deploy</Button>}
          </>
        }
      >
        {[...(service.type === "database" ? DB_TABS : APP_TABS).filter((t) => !t.to.endsWith("/settings") || may("update") || may("delete")),
          ...(isAdmin ? [{ label: "Access", to: "/projects/$id/services/$serviceId/permissions" as const }] : [])
        ].map(({ label, to }) => (
          <Link
            key={to}
            to={to}
            params={{ id: projectId, serviceId }}
            className={tabLinkCls}
            activeOptions={{ exact: false }}
          >
            {label}
          </Link>
        ))}
      </DetailPageHeader>

      {deployGuard.dialog}
      {(deployMutation.error || startMutation.error || stopMutation.error) && <p role="alert" className="mx-8 mt-4 text-sm text-destructive">{(deployMutation.error || startMutation.error || stopMutation.error)?.message}</p>}
      {/* A column, so a tab's save bar can reach the bottom of the window. */}
      <div className="flex flex-1 flex-col">
        <Outlet />
      </div>
    </div>
  )
}
