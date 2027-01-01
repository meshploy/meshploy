import { MetricTile, ResourceIntro } from "@/components/layout/resource-workbench"
import { createFileRoute, Link, useParams } from "@tanstack/react-router"
import { useEffect, useRef } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Loader2, Rocket, RotateCcw, ScrollText, Trash2, X } from "lucide-react"
import { services as servicesApi, buildConfigs as buildConfigsApi } from "@/lib/api"
import { DeployWebhookURL } from "@/components/services/deploy-webhook"
import { useDeployGuard } from "@/components/services/deploy-guard"
import { Button } from "@/components/ui/button"
import { deployments as deploymentsApi, type ApiDeployment } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { formatRelativeTime } from "@/lib/utils"

export const Route = createFileRoute(
  "/_app/projects/$id/services/$serviceId/deployments/"
)({
  component: DeploymentsTab,
})

const ACTIVE_STATUSES = new Set(["pending", "building", "deploying"])

const STATUS_DOT: Record<ApiDeployment["status"], string> = {
  pending:   "bg-muted-foreground/40",
  building:  "bg-amber-400 animate-pulse",
  deploying: "bg-blue-400 animate-pulse",
  running:   "bg-emerald-400",
  success:   "bg-emerald-400",
  failed:    "bg-destructive",
}

const STATUS_TEXT: Record<ApiDeployment["status"], string> = {
  pending:   "text-muted-foreground",
  building:  "text-amber-400",
  deploying: "text-blue-400",
  running:   "text-emerald-400",
  success:   "text-emerald-400",
  failed:    "text-destructive",
}

function DeploymentsTab() {
  const { id: projectId, serviceId } = useParams({
    from: "/_app/projects/$id/services/$serviceId/deployments/",
  })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)

  const { data: service } = useQuery({
    queryKey: ["service", orgId, projectId, serviceId],
    queryFn: () => servicesApi.get(orgId!, projectId, serviceId, token),
    enabled: !!orgId,
    staleTime: 30_000,
  })
  const isDatabase = service?.type === "database"

  const { data: bc } = useQuery({
    queryKey: ["build-config", orgId, projectId, serviceId],
    queryFn: () => buildConfigsApi.get(orgId!, projectId, serviceId, token),
    enabled: !!orgId && service?.type === "application",
    retry: false,
  })
  const queryClient = useQueryClient()

  const queryKey = ["deployments", orgId, projectId, serviceId]
  const servicesQueryKey = ["services", orgId, projectId]

  const { data: deploymentList = [], isLoading } = useQuery({
    queryKey,
    queryFn: () => deploymentsApi.list(orgId!, projectId, serviceId, token),
    enabled: !!orgId,
    refetchInterval: (query) => {
      const data = query.state.data as ApiDeployment[] | undefined
      return data?.some((d) => ACTIVE_STATUSES.has(d.status)) ? 3000 : false
    },
  })
  const isDeployed = isDatabase && deploymentList.length > 0

  // When active deployments settle, refresh service status in services list + overview.
  const wasActive = useRef(false)
  useEffect(() => {
    const active = deploymentList.some((d) => ACTIVE_STATUSES.has(d.status))
    if (wasActive.current && !active) {
      queryClient.invalidateQueries({ queryKey: ["board", orgId] })
      queryClient.invalidateQueries({ queryKey: ["services", orgId, projectId] })
      queryClient.invalidateQueries({ queryKey: ["service", orgId, projectId, serviceId] })
    }
    wasActive.current = active
  }, [deploymentList, orgId, projectId, serviceId, queryClient])

  const triggerMutation = useMutation({
    mutationFn: () => deploymentsApi.trigger(orgId!, projectId, serviceId, token),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["board", orgId] })
      queryClient.invalidateQueries({ queryKey })
      queryClient.invalidateQueries({ queryKey: servicesQueryKey })
    },
  })

  const deployGuard = useDeployGuard({ orgId, projectId, serviceId, token, build: () => triggerMutation.mutate() })

  return (
    <div className="console-page space-y-6">
      {deployGuard.dialog}
      <ResourceIntro title="Deployment history" description="Follow builds and rollouts, inspect output, and manage previous deployments." />
      <div className="resource-metrics">
        <MetricTile icon={Rocket} label="Deployments" value={isLoading ? "…" : deploymentList.length} detail="Recorded history" />
        <MetricTile icon={Loader2} label="In progress" value={isLoading ? "…" : deploymentList.filter(d => ACTIVE_STATUSES.has(d.status)).length} detail="Queued, building or rolling out" />
        {bc && (
          <MetricTile icon={RotateCcw} label="Images kept" value={bc.images_kept ?? "…"}
            detail={bc.rollback_enabled ? `Its last ${bc.image_retention}, to roll back to` : "Every image it builds"} />
        )}
      </div>
      {!isDatabase && bc?.deploy_token && orgId && (
        <div className="rounded-xl bg-card ring-1 ring-foreground/10 p-4 flex flex-col gap-2">
          <h2 className="text-sm font-medium">Deploy webhook URL</h2>
          <DeployWebhookURL
            orgId={orgId}
            projectId={projectId}
            serviceId={serviceId}
            deployToken={bc.deploy_token}
            description="Call this to build and roll out this service from a git provider, a CI job or anything else. Deploy-on-push is set up in the build configuration."
          />
        </div>
      )}

      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-medium">Deployments</h2>
          {isLoading && (
            <Loader2 className="h-3 w-3 animate-spin text-muted-foreground" />
          )}
          {!isLoading && (
            <span className="text-xs text-muted-foreground">
              {deploymentList.length}
            </span>
          )}
        </div>

        {(isDatabase || !isDeployed) && (
          <Button
            size="sm"
            className="gap-1.5"
            onClick={deployGuard.request}
            disabled={triggerMutation.isPending}
          >
            {triggerMutation.isPending ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
            ) : (
              <Rocket className="h-3.5 w-3.5" />
            )}
            {isDeployed ? "Re-deploy" : "Deploy"}
          </Button>
        )}
      </div>

      {triggerMutation.isError && (
        <div className="rounded-md bg-destructive/10 border border-destructive/20 px-3 py-2">
          <p className="text-xs text-destructive">
            {(triggerMutation.error as Error)?.message ?? "Failed to trigger deployment"}
          </p>
        </div>
      )}

      {isLoading ? (
        <div className="flex items-center justify-center h-40">
          <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
        </div>
      ) : deploymentList.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border/60 py-14 flex flex-col items-center gap-3">
          <Rocket className="h-7 w-7 text-muted-foreground/40" />
          <div className="text-center">
            <p className="text-sm text-muted-foreground">No deployments yet</p>
            <p className="text-xs text-muted-foreground/60 mt-0.5">
              {isDatabase ? "Deploy the database to start it" : "Trigger a deployment to build and deploy this service"}
            </p>
          </div>
          <Button
            size="sm"
            className="gap-1.5 mt-1"
            onClick={deployGuard.request}
            disabled={triggerMutation.isPending}
          >
            <Rocket className="h-3.5 w-3.5" />
            Deploy now
          </Button>
        </div>
      ) : (
        <div className="console-record-list rounded-xl border border-border overflow-hidden divide-y divide-border/40">
          {deploymentList.map((dep) => (
            <DeploymentRow
              key={dep.id}
              deployment={dep}
              projectId={projectId}
              serviceId={serviceId}
              current={dep.id === deploymentList.find((d) => d.status === "success")?.id}
            />
          ))}
        </div>
      )}
    </div>
  )
}

function DeploymentRow({
  deployment,
  projectId,
  serviceId,
  current,
}: {
  deployment: ApiDeployment
  projectId: string
  serviceId: string
  /** The newest successful one: what runs, so nothing to roll back to. */
  current: boolean
}) {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const queryClient = useQueryClient()
  const isActive = ACTIVE_STATUSES.has(deployment.status)
  const invalidate = () => queryClient.invalidateQueries({ queryKey: ["deployments", orgId, projectId, serviceId] })

  const cancelMutation = useMutation({
    mutationFn: () => deploymentsApi.cancel(orgId, projectId, serviceId, deployment.id, token),
    onSuccess: invalidate,
  })

  const deleteMutation = useMutation({
    mutationFn: () => deploymentsApi.deleteRecord(orgId, projectId, serviceId, deployment.id, token),
    onSuccess: invalidate,
  })

  const rollbackMutation = useMutation({
    mutationFn: () => deploymentsApi.rollback(orgId, projectId, serviceId, deployment.id, token),
    onSuccess: invalidate,
    // Found gone from the registry: the list now says so.
    onError: invalidate,
  })
  // Any deployment whose image is still kept can be gone back to, whatever
  // the limit on kept images says.
  const canRollBack = deployment.status === "success" && !current && !deployment.image_removed_at


  return (
    <div className="execution-history-row">
      {/* Status dot */}
      <span className={`h-1.5 w-1.5 rounded-full shrink-0 ${STATUS_DOT[deployment.status]}`} />

      {/* Status text + time + image */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 min-w-0 flex-1">
        <span className={`text-xs font-medium capitalize shrink-0 ${STATUS_TEXT[deployment.status]}`}>
          {deployment.status}
        </span>
        <span className="text-xs text-muted-foreground shrink-0">
          {formatRelativeTime(new Date(deployment.created_at))}
        </span>
        {deployment.image && (
          <code className="text-[11px] font-mono text-muted-foreground/50 truncate hidden sm:block">
            {deployment.image}
          </code>
        )}
        {deployment.image_removed_at && (
          <span className="text-[10px] text-muted-foreground/70 rounded-full border border-border/60 px-1.5"
            title="Removed from the registry to keep the service's images to its limit: it cannot be rolled back to">
            image removed
          </span>
        )}
        {rollbackMutation.isError && (
          <span className="w-full text-xs text-destructive">{(rollbackMutation.error as Error).message}</span>
        )}
      </div>

      {/* Actions */}
      <div className="flex items-center gap-0.5 shrink-0">
        <Button
          variant="ghost"
          size="sm"
          render={
            <Link
              to="/projects/$id/services/$serviceId/deployments/$deploymentId"
              params={{ id: projectId, serviceId, deploymentId: deployment.id }}
            />
          }
          className="text-muted-foreground/70 hover:text-foreground gap-1.5"
        >
          <ScrollText />
          Logs
        </Button>
        {isActive ? (
          <Button
            variant="ghost"
            size="icon-sm"
            onClick={() => cancelMutation.mutate()}
            disabled={cancelMutation.isPending}
            title="Cancel deployment"
            className="text-muted-foreground/50 hover:text-destructive"
          >
            {cancelMutation.isPending ? <Loader2 className="animate-spin" /> : <X />}
          </Button>
        ) : (
          <>
            {canRollBack && (
              <Button
                variant="ghost"
                size="icon-sm"
                onClick={() => rollbackMutation.mutate()}
                disabled={rollbackMutation.isPending}
                title="Roll back to this deployment"
                className="text-muted-foreground/50 hover:text-foreground"
              >
                {rollbackMutation.isPending ? <Loader2 className="animate-spin" /> : <RotateCcw />}
              </Button>
            )}
            <Button
              variant="ghost"
              size="icon-sm"
              onClick={() => deleteMutation.mutate()}
              disabled={deleteMutation.isPending}
              title="Delete record"
              className="text-muted-foreground/50 hover:text-destructive"
            >
              {deleteMutation.isPending ? <Loader2 className="animate-spin" /> : <Trash2 />}
            </Button>
          </>
        )}
      </div>
    </div>
  )
}
