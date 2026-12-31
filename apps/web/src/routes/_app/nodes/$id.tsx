import { MeshAccessPanel } from "@/components/nodes/mesh-access"
import { ResourcePanel, ResourceIntro, StatusPill } from "@/components/layout/resource-workbench"
import { createFileRoute, useNavigate, Link } from "@tanstack/react-router"
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query"
import {
  Cpu,
  HardDrive,
  MemoryStick,
  Server, Smartphone,
  Loader2,
  ServerCrash,
  Tag,
  Globe,
  Clock,
  CheckCircle2,
  XCircle,
  Trash2,
  SquareTerminal,
  Network,
  ShieldCheck,
  Shield,
  Pencil,
  Check,
  X,
} from "lucide-react"
import { HostContainers } from "@/components/nodes/host-containers"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Switch } from "@/components/ui/switch"
import { NOTICE_GATEWAY_BUILDS, nodes as nodesApi, system as systemApi, toNode, type ApiNodeMetrics } from "@/lib/api"
import type { MeshRole } from "@/types"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore, useIsAdmin } from "@/store/org-store"
import { useTabStore } from "@/store/tab-store"
import { useMetricsStore, type RawSample } from "@/store/metrics-store"
import { MetricsHistory, type HistorySeries, type LiveTail } from "@/components/metrics/metrics-history"
import { formatBytes } from "@/components/metrics/format-bytes"
import { metrics as metricsApi, type ApiNodeMetricSample } from "@/lib/api"

const NODE_HISTORY: HistorySeries<ApiNodeMetricSample>[] = [
  { label: "CPU", icon: <Cpu className="h-4 w-4" />, color: "oklch(0.65 0.18 250)", value: (p) => p.cpu_pct, format: (v) => `${v.toFixed(0)}%`, domain: [0, 100] },
  { label: "Memory", icon: <MemoryStick className="h-4 w-4" />, color: "oklch(0.65 0.18 300)", value: (p) => (p.mem_total ? (100 * p.mem_used) / p.mem_total : null), format: (v) => `${v.toFixed(0)}%`, domain: [0, 100] },
  { label: "Disk", icon: <HardDrive className="h-4 w-4" />, color: "oklch(0.72 0.18 70)", value: (p) => (p.disk_total ? (100 * p.disk_used) / p.disk_total : null), format: (v) => `${v.toFixed(0)}%`, domain: [0, 100] },
  { label: "Network", icon: <Network className="h-4 w-4" />, color: "oklch(0.65 0.18 200)", value: (p) => p.net_rx_bps + p.net_tx_bps, format: (v) => `${formatBytes(v)}/s` },
]
import { RolePicker } from "@/components/nodes/role-picker"
import { CLUSTER_ROLES } from "@/components/nodes/node-roles"
import { RoleChangeDialog } from "@/components/nodes/role-change-dialog"
import { formatRelativeTime } from "@/lib/utils"
import { useState, useEffect, useRef, useMemo } from "react"
import { TermInfo } from "@/help/term"

function toRawSample(ts: number, m: ApiNodeMetrics): RawSample {
  return {
    ts,
    cpuTotal: m.cpu_total_seconds,
    cpuIdle: m.cpu_idle_seconds,
    cpuCores: m.cpu_cores,
    memTotal: m.memory_total_bytes,
    memAvail: m.memory_available_bytes,
    diskTotal: m.disk_total_bytes,
    diskAvail: m.disk_avail_bytes,
    netRx: m.net_rx_bytes,
    netTx: m.net_tx_bytes,
  }
}

interface ComputedMetrics {
  cpuPct: number | null
  cpuCoresUsed: number | null
  cpuCores: number
  memUsedGB: number
  memTotalGB: number
  diskUsedGB: number
  diskTotalGB: number
  netRxBps: number | null
  netTxBps: number | null
  /** Each reading against the one before it, in NODE_HISTORY's order: CPU, memory, disk, network. */
  tail: LiveTail["points"]
}

function computeMetrics(history: RawSample[]): ComputedMetrics | null {
  if (history.length === 0) return null
  const latest = history[history.length - 1]
  const prev = history.length > 1 ? history[history.length - 2] : null
  const GB = 1_073_741_824
  const pct = (total: number, avail: number) => (total > 0 ? (1 - avail / total) * 100 : null)

  let cpuPct: number | null = null
  let netRxBps: number | null = null
  let netTxBps: number | null = null
  if (prev) {
    const dTotal = latest.cpuTotal - prev.cpuTotal
    if (dTotal > 0) cpuPct = (1 - (latest.cpuIdle - prev.cpuIdle) / dTotal) * 100
    const dtS = (latest.ts - prev.ts) / 1000
    if (dtS > 0) {
      netRxBps = (latest.netRx - prev.netRx) / dtS
      netTxBps = (latest.netTx - prev.netTx) / dtS
    }
  }

  const tail: LiveTail["points"] = []
  for (let i = 1; i < history.length; i++) {
    const c = history[i]
    const p = history[i - 1]
    const dT = c.cpuTotal - p.cpuTotal
    const dt = (c.ts - p.ts) / 1000
    tail.push({
      t: c.ts,
      values: [
        dT > 0 ? (1 - (c.cpuIdle - p.cpuIdle) / dT) * 100 : null,
        pct(c.memTotal, c.memAvail),
        pct(c.diskTotal, c.diskAvail),
        dt > 0 ? (c.netRx - p.netRx + c.netTx - p.netTx) / dt : null,
      ],
    })
  }

  return {
    cpuPct,
    cpuCoresUsed: cpuPct !== null ? (cpuPct / 100) * latest.cpuCores : null,
    cpuCores: latest.cpuCores,
    memUsedGB: (latest.memTotal - latest.memAvail) / GB,
    memTotalGB: latest.memTotal / GB,
    diskUsedGB: (latest.diskTotal - latest.diskAvail) / GB,
    diskTotalGB: latest.diskTotal / GB,
    netRxBps,
    netTxBps,
    tail,
  }
}

const EMPTY_HISTORY: RawSample[] = []

export const Route = createFileRoute("/_app/nodes/$id")({
  // build=off comes from the overview's "still runs builds" row: the gateway's
  // page opens on the change it suggests, still to be confirmed.
  validateSearch: (search: Record<string, unknown>): { build?: "off" } => (search.build === "off" ? { build: "off" } : {}),
  component: NodeDetailPage,
})

function NodeDetailPage() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const isAdmin = useIsAdmin()
  const { id } = Route.useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [confirmDelete, setConfirmDelete] = useState(false)
  const openTab = useTabStore((s) => s.openTab)

  const { data: node, isPending, isError, error } = useQuery({
    queryKey: ["node", orgId, id],
    queryFn: () => nodesApi.get(orgId!, id, token),
    enabled: !!orgId,
    select: toNode,
    throwOnError: false,
    // Watch a removal that is waiting for Headscale finish.
    refetchInterval: (q) => (q.state.data?.removal_requested_at ? 15000 : false),
  })

  const { data: metricsData, dataUpdatedAt } = useQuery({
    queryKey: ["node-metrics", orgId, id],
    queryFn: () => nodesApi.getMetrics(orgId!, id, token),
    enabled: !!orgId,
    refetchInterval: 5000,
    retry: false,
    throwOnError: false,
  })

  const history = useMetricsStore(state => state.history[id] ?? EMPTY_HISTORY)
  const addSample = useMetricsStore(state => state.addSample)
  const prevUpdatedAt = useRef(history.length > 0 ? history[history.length - 1].ts : 0)

  useEffect(() => {
    if (!metricsData || dataUpdatedAt === prevUpdatedAt.current) return
    if (typeof metricsData.cpu_total_seconds !== "number") return
    prevUpdatedAt.current = dataUpdatedAt
    addSample(id, toRawSample(dataUpdatedAt, metricsData))
  }, [metricsData, dataUpdatedAt, id, addSample])

  const computed = useMemo(() => computeMetrics(history), [history])
  const live = useMemo<LiveTail | undefined>(() => {
    if (!computed) return undefined
    const c = computed
    return {
      points: c.tail,
      details: [
        c.cpuCoresUsed !== null ? `${c.cpuCores} vCPU · ${c.cpuCoresUsed.toFixed(2)} in use` : `${c.cpuCores} vCPU`,
        `${c.memUsedGB.toFixed(1)} / ${c.memTotalGB.toFixed(1)} GB`,
        `${c.diskUsedGB.toFixed(0)} / ${c.diskTotalGB.toFixed(0)} GB`,
        c.netRxBps !== null && c.netTxBps !== null ? `↓ ${formatBytes(c.netRxBps)}/s · ↑ ${formatBytes(c.netTxBps)}/s` : undefined,
      ],
    }
  }, [computed])

  const deleteMutation = useMutation({
    mutationFn: () => nodesApi.delete(orgId!, id, token),
    onSuccess: (res) => {
      queryClient.invalidateQueries({ queryKey: ["nodes", orgId] })
      if (res?.removed ?? true) {
        navigate({ to: "/nodes" })
        return
      }
      setConfirmDelete(false)
      queryClient.invalidateQueries({ queryKey: ["node", orgId, id] })
    },
  })
  const review = useMutation({
    mutationFn: () => nodesApi.review(orgId!, id, token),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["node", orgId, id] })
      queryClient.invalidateQueries({ queryKey: ["nodes", orgId] })
      queryClient.invalidateQueries({ queryKey: ["overview", orgId] })
    },
  })

  const cancelRemoval = useMutation({
    mutationFn: () => nodesApi.cancelRemoval(orgId!, id, token),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["node", orgId, id] })
      queryClient.invalidateQueries({ queryKey: ["nodes", orgId] })
    },
  })

  if (isPending) {
    return (
      <div className="flex items-center justify-center h-64 gap-2 text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" />
        <span className="text-sm">Loading node…</span>
      </div>
    )
  }

  if (isError || !node) {
    return (
      <div className="flex flex-col items-center justify-center h-64 gap-3 text-muted-foreground">
        <ServerCrash className="h-8 w-8 text-destructive/60" />
        <p className="text-sm">Failed to load node</p>
        <p className="text-xs text-muted-foreground/60">{(error as Error)?.message}</p>
      </div>
    )
  }

  return (
    <div className="console-page p-6 space-y-6">
      <Link to="/nodes" className="inline-flex text-xs text-muted-foreground hover:text-primary">← Back to nodes</Link>
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        {/* Takes the room the actions leave, so an error under the name wraps instead of pushing them down. */}
        <div className="flex min-w-0 flex-1 basis-0 items-center gap-3">
          <span className="accent-icon-tile shrink-0">{node.os === "phone" ? <Smartphone className="size-5"/> : <Server className="size-5"/>}</span>
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <NodeName node={node} orgId={orgId!} token={token} editable={isAdmin} />{/* A phone away is an ordinary day, not a fault. */}<StatusPill status={node.os === "phone" && node.status === "offline" ? "away" : node.status}/>
              <Badge variant={node.k3sRole === "server" ? "default" : "secondary"} className="text-xs">
                {node.meshRole === "mesh" ? "mesh only" : node.k3sRole}
              </Badge>
            </div>
            <div className="flex items-center gap-3 mt-0.5">
              <code className="text-xs font-mono text-muted-foreground">{node.tailscaleIP}</code>
              {node.status !== "online" && (
                <span className="text-xs text-muted-foreground">
                  {(() => {
                    const seen = node.lastSeenAt ?? node.headscaleLastSeen
                    return seen ? `Last seen ${formatRelativeTime(seen)}` : "Never seen"
                  })()}
                </span>
              )}
            </div>
          </div>
        </div>

        {/* Actions */}
        <div className="flex items-center gap-2">
          {isAdmin && node.k3sRole !== "server" && (
            <>
              {node.meshRole !== "mesh" && (
              <Button
                variant="outline"
                size="sm"
                className="gap-1.5"
                disabled={node.status !== "online" || !node.k8sMember}
                title={!node.k8sMember ? "The terminal runs through K3s, and this node is not in the cluster" : undefined}
                onClick={() => openTab({
                  id: node.id,
                  type: "terminal",
                  label: node.name,
                  payload: { nodeId: node.id, nodeLabel: node.name, nodeMeshIP: node.tailscaleIP },
                })}
              >
                <SquareTerminal className="h-3.5 w-3.5" />
                Terminal
              </Button>
              )}
              {!node.removalRequestedAt && (
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-muted-foreground hover:text-destructive hover:bg-destructive/10 gap-1.5"
                  onClick={() => { deleteMutation.reset(); setConfirmDelete(true) }}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  Remove
                </Button>
              )}
            </>
          )}

        </div>
      </div>

      <Dialog open={confirmDelete} onOpenChange={(open) => { if (!deleteMutation.isPending) setConfirmDelete(open) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove {node.name}?</DialogTitle>
            <DialogDescription>It leaves the mesh{node.os !== "phone" && ", the cluster"} and Meshploy.</DialogDescription>
          </DialogHeader>
          <div className="space-y-4 text-sm">
            <div>
              <p className="font-medium">Removed</p>
              <ul className="mt-1.5 list-disc space-y-1 pl-5 text-muted-foreground">
                <li>Its Headscale peer, so the machine loses its mesh access.</li>
                {node.os !== "phone" && <li>Its Kubernetes node, so services running there move to other nodes.</li>}
                <li>Its Meshploy record.{node.os !== "phone" && " Services and volumes pinned to it are unpinned."}</li>
              </ul>
            </div>
            <div>
              <p className="font-medium">Stays on the machine</p>
              <ul className="mt-1.5 list-disc space-y-1 pl-5 text-muted-foreground">
                {node.os === "phone" ? <li>The Tailscale app. Remove it from the phone if it is no longer needed.</li> : <>
                  <li>Tailscale, the K3s agent and the Meshploy CLI. Run <code className="font-mono text-foreground">sudo meshploy node uninstall</code> there to remove them.</li>
                  <li>Data on volumes stored on it.</li>
                </>}
              </ul>
            </div>
            <p className="text-xs text-muted-foreground">If Headscale can&apos;t be reached, the node waits and is removed once it can.</p>
          </div>
          {deleteMutation.isError && (
            <p role="alert" className="text-sm text-destructive">Could not remove the node: {(deleteMutation.error as Error).message}</p>
          )}
          <DialogFooter>
            <Button variant="outline" disabled={deleteMutation.isPending} onClick={() => setConfirmDelete(false)}>
              Cancel
            </Button>
            <Button variant="destructive" disabled={deleteMutation.isPending} onClick={() => deleteMutation.mutate()}>
              {deleteMutation.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Remove node
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {deleteMutation.isError && !confirmDelete && (
        <p role="alert" className="text-sm text-destructive">Could not remove the node: {(deleteMutation.error as Error).message}</p>
      )}
      {node.needsReview && isAdmin && !node.removalRequestedAt && (
        <div role="status" className="rounded-lg border border-sky-500/30 bg-sky-500/5 p-4 space-y-3">
          <div>
            <p className="text-sm font-medium">New: joined by itself{node.createdAt ? ` ${formatRelativeTime(node.createdAt)}` : ""}</p>
            <p className="mt-1 text-xs text-muted-foreground leading-relaxed">
              Someone added this machine with a token, so it is on the network now. Check it is one you expect: its name, its
              owner, and what it can reach on the network. If it is not, remove it.
            </p>
          </div>
          <div className="flex gap-2">
            <Button size="sm" variant="outline" disabled={review.isPending} onClick={() => review.mutate()}>
              {review.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Looks right
            </Button>
          </div>
          {review.isError && <p role="alert" className="text-xs text-destructive">{(review.error as Error).message}</p>}
        </div>
      )}
      {node.removalRequestedAt && (
        <div role="status" className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-4 space-y-3">
          <div>
            {/* The reason decides the heading: a removal can also be held up by
                something still pointing at the node, and calling that "waiting
                for Headscale" sent people to look at the wrong thing. */}
            <p className="text-sm font-medium">
              {node.removalError && !node.removalError.includes("Headscale")
                ? "Removing: not finished yet"
                : "Removing: waiting for Headscale"}
            </p>
            <p className="mt-1 text-xs text-muted-foreground leading-relaxed">
              {node.removalError || "Headscale has not confirmed the node's peer is gone."} Meshploy retries every minute. Until it finishes the node stays, so the machine cannot rejoin unnoticed.
            </p>
          </div>
          <div className="flex gap-2">
            <Button size="sm" variant="outline" disabled={deleteMutation.isPending} onClick={() => deleteMutation.mutate()}>
              {deleteMutation.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Retry now
            </Button>
            <Button size="sm" variant="ghost" disabled={cancelRemoval.isPending} onClick={() => cancelRemoval.mutate()}>
              Cancel removal
            </Button>
          </div>
          {cancelRemoval.isError && <p role="alert" className="text-xs text-destructive">{(cancelRemoval.error as Error).message}</p>}
        </div>
      )}

      <ResourceIntro
        title="Capacity and utilization"
        description={node.os === "windows" ? "Metrics are not collected from Windows nodes yet." : node.os === "phone" ? "Metrics are not collected from phones." : "What this node uses now, and over the range you pick."}
      />
      {node.os === "windows" || node.os === "phone" ? (
        <div className="grid gap-3 grid-cols-2 lg:grid-cols-3">
          <SpecCard icon={<Cpu className="h-4 w-4" />} label="CPU" value={node.cpuCores ? `${node.cpuCores} cores` : "—"} />
          <SpecCard icon={<MemoryStick className="h-4 w-4" />} label="Memory" value={node.memoryGB ? `${node.memoryGB.toFixed(1)} GB` : "—"} />
          <SpecCard icon={<HardDrive className="h-4 w-4" />} label="Disk" value={node.diskGB ? `${node.diskGB.toFixed(0)} GB` : "—"} />
        </div>
      ) : (
        <MetricsHistory
          queryKey={["node", orgId, id]}
          load={(range) => metricsApi.nodeHistory(orgId!, id, range, token)}
          series={NODE_HISTORY}
          empty="Nothing stored yet. Readings start once the node has been online a few minutes with node_exporter."
          live={live}
        />
      )}

      <ResourceIntro title="Connectivity and role" description="Mesh membership, cluster readiness and workload scheduling for this node." />
      {/* Two-column info area */}
      <div className="resource-overview-columns"><div className="space-y-6">
        {/* Headscale Peer */}
        <InfoCard title="Headscale Peer">
          {node.headscaleId ? (
            <dl className="space-y-2.5">
              <InfoRow icon={<Server className="h-3.5 w-3.5" />} label="Peer ID" value={node.headscaleId} mono />
              <InfoRow
                icon={
                  node.headscaleOnline
                    ? <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />
                    : <XCircle className="h-3.5 w-3.5 text-muted-foreground/60" />
                }
                label="Status"
                value={node.headscaleOnline ? "Online" : "Offline"}
                valueClass={node.headscaleOnline ? "text-emerald-400" : "text-muted-foreground"}
              />
              {node.headscaleFQDN && (
                <InfoRow icon={<Globe className="h-3.5 w-3.5" />} label="Mesh Domain" value={node.headscaleFQDN} mono />
              )}
              {node.headscaleLastSeen && !node.headscaleOnline && (
                <InfoRow
                  icon={<Clock className="h-3.5 w-3.5" />}
                  label="Last Seen"
                  value={formatRelativeTime(node.headscaleLastSeen)}
                />
              )}
              {node.headscaleExpiry && (
                <InfoRow
                  icon={<Clock className="h-3.5 w-3.5" />}
                  label="Key Expires"
                  value={node.headscaleExpiry.toLocaleDateString()}
                />
              )}
              {node.headscaleTags.length > 0 && (
                <div className="flex items-start gap-2">
                  <Tag className="h-3.5 w-3.5 text-muted-foreground mt-0.5 shrink-0" />
                  <div className="flex flex-wrap gap-1">
                    {node.headscaleTags.map((t) => (
                      <Badge key={t} variant="outline" className="text-[11px] px-1.5 py-0 h-4.5 font-mono">
                        {t}
                      </Badge>
                    ))}
                  </div>
                </div>
              )}
            </dl>
          ) : (
            <p className="text-sm text-muted-foreground">Not found in Headscale.</p>
          )}
        </InfoCard>

        {/* K8s Cluster */}
        <InfoCard title="Cluster">
          {node.k8sMember ? (
            <dl className="space-y-2.5">
              <InfoRow
                icon={<CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />}
                label="Membership"
                value="In Cluster"
                valueClass="text-emerald-400"
              />
              {node.k8sNodeName && (
                <InfoRow icon={<Server className="h-3.5 w-3.5" />} label="Node Name" value={node.k8sNodeName} mono />
              )}
              <InfoRow
                icon={
                  node.k8sReady
                    ? <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />
                    : <XCircle className="h-3.5 w-3.5 text-amber-400" />
                }
                label="Ready"
                value={node.k8sReady ? "Ready" : "Not Ready"}
                valueClass={node.k8sReady ? "text-emerald-400" : "text-amber-400"}
              />
              {node.k3sVersion && (
                <InfoRow icon={<Server className="h-3.5 w-3.5" />} label="K3s version" value={node.k3sVersion} mono />
              )}
              <SandboxRow node={node} />
            </dl>
          ) : (
            <p className="text-sm text-muted-foreground">{node.meshRole === "mesh" ? "Mesh only: not part of the cluster. Routes can reach its ports: in a project, Routes → New route → Node + port." : "Not joined to the k3s cluster."}</p>
          )}
        </InfoCard>
      </div><aside className="space-y-6">

      {/* Role controls */}
      {node.k3sRole === "server"
        ? <ServerBuildToggle node={node} orgId={orgId!} token={token} />
        : node.meshRole === "mesh"
          ? <><MeshOnlyRole os={node.os} /><MeshAccessPanel node={node} orgId={orgId!} token={token} isAdmin={isAdmin} /></>
          : isAdmin
            ? <NodeRolePicker node={node} orgId={orgId!} token={token} />
            : <NodeRoleSummary node={node} />
      }
      {isAdmin && node.meshRole !== "mesh" && <FreeSpacePanel node={node} orgId={orgId!} token={token} />}

      </aside></div>
      {/* What else this machine runs - a line, with the list itself on the
          Discovery page. Gateway-only: the host agent reports there, and it
          hides itself anywhere else. An owner's or admin's, like Discovery. */}
      {isAdmin && <HostContainers orgId={orgId!} nodeId={node.id} token={token} />}

      {/* Active Projects */}
      {node.activeProjects.length > 0 && (
        <section className="space-y-3">
          <h2 className="text-sm font-medium text-foreground">
            Active Projects{" "}
            <span className="text-muted-foreground font-normal">({node.activeProjects.length})</span>
          </h2>
          <div className="flex flex-wrap gap-2">
            {node.activeProjects.map((ns) => (
              <Badge key={ns} variant="secondary" className="font-mono text-xs">
                {ns}
              </Badge>
            ))}
          </div>
        </section>
      )}
    </div>
  )
}

// ─── Free up space ────────────────────────────────────────────────────────────

// A node keeps the images it has run; a daily cleanup removes those no app has
// used for a day, and this does it now, for a disk that cannot wait.
function FreeSpacePanel({ node, orgId, token }: { node: ReturnType<typeof toNode>; orgId: string; token: string }) {
  const queryClient = useQueryClient()
  const free = useMutation({
    mutationFn: () => nodesApi.freeSpace(orgId, node.id, token),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["overview"] })
    },
  })
  const gateway = node.k3sRole === "server"
  return (
    <ResourcePanel
      title="Disk space"
      description={`Removes the images no app on this node uses. Running apps keep theirs, and an earlier one comes back from the registry on rollback.${gateway ? " On the gateway the registry also drops what it no longer lists." : ""}`}
    >
      <div className="flex flex-wrap items-center gap-3">
        <Button size="sm" variant="outline" disabled={free.isPending} onClick={() => free.mutate()}>
          {free.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <HardDrive className="h-3.5 w-3.5" />}
          {free.isPending ? "Freeing space…" : "Free up space"}
        </Button>
        {free.isSuccess && (
          <p role="status" className="text-xs text-muted-foreground">
            {free.data.images_removed === 0
              ? "No unused images to remove."
              : `Removed ${free.data.images_removed} unused ${free.data.images_removed === 1 ? "image" : "images"}.`}
            {free.data.registry_cleanup && " The registry is cleaning up too."}
            {" "}The disk figure catches up within a minute.
          </p>
        )}
      </div>
      {free.isError && <p role="alert" className="mt-2 text-xs text-destructive">{(free.error as Error).message}</p>}
    </ResourcePanel>
  )
}

// The node's name, edited in place as a project's or the organization's is.
// MagicDNS follows it; the hostname, the cluster's name for it, stays.
function NodeName({ node, orgId, token, editable }: { node: ReturnType<typeof toNode>; orgId: string; token: string; editable: boolean }) {
  const queryClient = useQueryClient()
  const [editing, setEditing] = useState(false)
  const [name, setName] = useState(node.name)
  const rename = useMutation({
    mutationFn: () => nodesApi.update(orgId, node.id, { display_name: name.trim().toLowerCase() }, token),
    onSuccess: (updated) => {
      queryClient.setQueryData(["node", orgId, node.id], updated)
      queryClient.invalidateQueries({ queryKey: ["nodes", orgId] })
      setEditing(false)
    },
  })
  const cancel = () => { setEditing(false); rename.reset() }
  const save = () => (name.trim().toLowerCase() === node.name ? cancel() : rename.mutate())

  if (!editing) {
    return (
      <>
        <h1 className="text-xl font-semibold tracking-tight">{node.name}</h1>
        {editable && (
          <Button size="icon-sm" variant="ghost" className="text-muted-foreground" aria-label="Rename node"
            onClick={() => { setName(node.name); setEditing(true) }}>
            <Pencil className="h-3.5 w-3.5" />
          </Button>
        )}
      </>
    )
  }
  // Items of the title row: the error wraps onto a line of its own under it.
  return (
    <>
      <div className="flex items-center gap-1">
        <Input
          aria-label="Node name"
          aria-invalid={rename.isError}
          aria-describedby={rename.isError ? "node-name-error" : undefined}
          value={name}
          maxLength={63}
          autoFocus
          className="h-9 w-64 text-sm"
          onChange={(e) => { setName(e.target.value); rename.reset() }}
          onKeyDown={(e) => { if (e.key === "Enter") save(); if (e.key === "Escape") cancel() }}
        />
        <Button size="icon" variant="ghost" className="h-9 w-9 shrink-0" aria-label="Save name" onClick={save} disabled={!name.trim() || rename.isPending}>
          {rename.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5 text-primary" />}
        </Button>
        <Button size="icon" variant="ghost" className="h-9 w-9 shrink-0" aria-label="Cancel" onClick={cancel}>
          <X className="h-3.5 w-3.5" />
        </Button>
      </div>
      {rename.isError && <p id="node-name-error" role="alert" className="order-last basis-full text-xs text-destructive">{(rename.error as Error).message}</p>}
    </>
  )
}

// ─── Server build toggle ──────────────────────────────────────────────────────

function ServerBuildToggle({ node, orgId, token }: { node: ReturnType<typeof toNode>; orgId: string; token: string }) {
  const queryClient = useQueryClient()
  const isBuilder = node.meshRole === "workload_builder" || node.meshRole === "builder"
  // Turning this off is the same change a worker's picker makes, and can leave
  // the cluster with nowhere to build - which on a single-server install is the
  // common case. It gets the same confirmation.
  const [proposed, setProposed] = useState<MeshRole | null>(null)
  const { build } = Route.useSearch()
  const navigate = useNavigate()

  const { data: rawNodes = [], isSuccess: nodesLoaded } = useQuery({
    queryKey: ["nodes", orgId],
    queryFn: () => nodesApi.list(orgId, token),
    enabled: !!orgId,
  })
  // Another online cluster node that takes builds: the gateway need not.
  const otherBuilders = rawNodes.map(toNode).filter((n) => n.id !== node.id && n.status === "online" &&
    (n.meshRole === "workload_builder" || n.meshRole === "builder"))

  const { data: notices } = useQuery({
    queryKey: ["dismissed-notices"],
    queryFn: () => systemApi.dismissedNotices(token),
    enabled: isBuilder && otherBuilders.length > 0,
    staleTime: Infinity,
  })
  const kept = notices?.dismissed.includes(NOTICE_GATEWAY_BUILDS) ?? false
  const keep = useMutation({
    mutationFn: () => systemApi.dismissNotice(NOTICE_GATEWAY_BUILDS, token),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["dismissed-notices"] }),
  })

  // Arriving from the overview's row opens the change once, then forgets it.
  const [asked, setAsked] = useState(false)
  if (build === "off" && !asked && nodesLoaded) {
    setAsked(true)
    if (isBuilder) setProposed("workload")
  }
  useEffect(() => {
    if (asked) navigate({ to: ".", search: {}, replace: true })
  }, [asked, navigate])

  const { mutate: toggle, isPending } = useMutation({
    mutationFn: (enable: boolean) =>
      nodesApi.update(orgId, node.id, { mesh_role: enable ? "workload_builder" : "workload" }, token),
    onSuccess: (updated) => {
      queryClient.setQueryData(["node", orgId, node.id], updated)
      queryClient.invalidateQueries({ queryKey: ["nodes", orgId] })
    },
  })

  return (
    <ResourcePanel
      title="Build node"
      description="Allow build jobs to schedule on this gateway node. On by default, so a single server can build; turn it off to keep builds on your other nodes."
    >
      <div className="flex items-center justify-between">
          <div className="space-y-0.5">
            <div className="flex items-center gap-2">
              <p className="text-xs font-medium text-foreground">Act as build node</p>
              <TermInfo id="nodes.build-node" />
              {isBuilder && (
                <span className="text-[11px] font-medium px-1.5 py-0.5 rounded-full bg-emerald-500/15 text-emerald-400 border border-emerald-500/20">
                  Active
                </span>
              )}
            </div>
            <p className="text-[11px] text-muted-foreground">
              Adds <code className="font-mono">meshploy.com/role=builder</code> label — build jobs can land here.
              No <code className="font-mono">NoSchedule</code> taint on the gateway.
            </p>
          </div>
          <div className="ml-4 shrink-0">
            {isPending
              ? <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
              : <Switch
                  checked={isBuilder}
                  onCheckedChange={(val) => (val ? toggle(true) : setProposed("workload"))}
                />
            }
          </div>
      </div>
      {isBuilder && (
        <div className="mt-3 space-y-2 rounded-lg border border-border/60 bg-muted/20 px-3 py-2.5 text-[11px] leading-relaxed text-muted-foreground">
          {otherBuilders.length > 0 ? (
            <>
              <p>
                {otherBuilders.map((n) => n.name).join(", ")} can take builds. A build runs privileged, so anyone who can deploy
                from Git can reach the machine it runs on; off the gateway, that machine is not the one holding the control plane and the database.
              </p>
              {!kept && (
                <button type="button" disabled={keep.isPending} onClick={() => keep.mutate()}
                  className="text-foreground underline-offset-2 hover:underline disabled:opacity-50">
                  Keep building here
                </button>
              )}
            </>
          ) : (
            <p>
              A build runs privileged, so anyone who can deploy from Git can reach this machine. With one server it has to build;
              add a build node and turn this off to keep builds away from the gateway.
            </p>
          )}
        </div>
      )}
      <RoleChangeDialog
        node={node}
        to={proposed}
        nodes={rawNodes.map(toNode)}
        onCancel={() => setProposed(null)}
        onConfirm={() => {
          toggle(false)
          setProposed(null)
        }}
      />
    </ResourcePanel>
  )
}

// A mesh-only node's role is set when it is installed: moving it into the
// cluster means installing K3s on the machine.
// What a member sees in place of the picker: the same fact, without the
// controls. The API refuses a role change from a member, and a control that
// always fails is worse than none.
function NodeRoleSummary({ node }: { node: ReturnType<typeof toNode> }) {
  const label = node.meshRole === "builder"
    ? "Builds only"
    : node.meshRole === "workload"
      ? "Workloads only"
      : "Workloads and builds"
  return (
    <ResourcePanel title="Node role">
      <p className="text-sm font-medium text-foreground">{label}</p>
      <p className="mt-1 text-xs text-muted-foreground">An administrator can change this.</p>
    </ResourcePanel>
  )
}

function MeshOnlyRole({ os }: { os: string }) {
  const other = os === "darwin" ? "macOS" : os === "windows" ? "Windows" : os === "phone" ? "Phone" : ""
  return (
    <ResourcePanel title="Node role">
      <p className="text-sm font-medium text-foreground">Mesh only{other && ` · ${other}`}</p>
      <p className="mt-1 text-xs text-muted-foreground">
        On the mesh, not in the cluster: nothing is scheduled here, and routes can reach its ports.{" "}
        {os === "phone"
          ? "A phone cannot join the cluster, so it stays mesh only."
          : other
          ? `A ${other} machine cannot join the cluster, so it stays mesh only.`
          : "Moving it into the cluster means installing K3s on the machine."}
      </p>
    </ResourcePanel>
  )
}

// ─── Node role picker ─────────────────────────────────────────────────────────

function NodeRolePicker({ node, orgId, token }: { node: ReturnType<typeof toNode>; orgId: string; token: string }) {
  const queryClient = useQueryClient()
  const [pending, setPending] = useState<MeshRole | null>(null)
  // The role a click asked for, held until the consequences have been read.
  const [proposed, setProposed] = useState<MeshRole | null>(null)

  // What else the cluster has. The dialog's sharpest line - "this is the only
  // node that can build" - is about the others, not this one.
  const { data: rawNodes = [] } = useQuery({
    queryKey: ["nodes", orgId],
    queryFn: () => nodesApi.list(orgId, token),
    enabled: !!orgId,
  })

  const { mutate: updateRole } = useMutation({
    mutationFn: (role: MeshRole) => nodesApi.update(orgId, node.id, { mesh_role: role }, token),
    onMutate: (role) => setPending(role),
    onSettled: () => setPending(null),
    onSuccess: (updated) => {
      queryClient.setQueryData(["node", orgId, node.id], updated)
      queryClient.invalidateQueries({ queryKey: ["nodes", orgId] })
    },
  })

  return (
    // The same block the panels beside it use, so a setting does not read as
    // loose text floating next to cards.
    <ResourcePanel title="Node role">
      {/* The same picker the cluster page mints a token with, so the choice is
          described the same way whether it is made before the machine joins or
          changed afterwards. */}
      <RolePicker
        value={node.meshRole}
        onChange={(role) => !pending && role !== node.meshRole && setProposed(role)}
        options={CLUSTER_ROLES}
        busy={pending}
      />
      <RoleChangeDialog
        node={node}
        to={proposed}
        nodes={rawNodes.map(toNode)}
        onCancel={() => setProposed(null)}
        onConfirm={() => {
          if (proposed) updateRole(proposed)
          setProposed(null)
        }}
      />
      {!node.k8sMember && (
        <p className="mt-3 text-xs text-amber-400">Not in the cluster: the role takes effect once this node joins.</p>
      )}
    </ResourcePanel>
  )
}

// ─── Live metric components ───────────────────────────────────────────────────

function SpecCard({
  icon,
  label,
  value,
  mono,
}: {
  icon: React.ReactNode
  label: string
  value: string
  mono?: boolean
}) {
  return (
    <div className="quiet-surface rounded-xl border border-border bg-card p-5 space-y-3">
      <div className="flex items-center gap-1.5 text-muted-foreground">
        {icon}
        <span className="text-xs font-medium">{label}</span>
      </div>
      <p className={`text-sm font-medium text-foreground ${mono ? "font-mono" : ""}`}>{value}</p>
    </div>
  )
}

// Whether sandboxed projects can be scheduled here: the label
// `meshploy install sandbox` puts on the node once gVisor runs.
function SandboxRow({ node }: { node: ReturnType<typeof toNode> }) {
  if (node.k3sLabels["meshploy.com/sandbox"] === "true") {
    return (
      <InfoRow
        icon={<ShieldCheck className="h-3.5 w-3.5 text-emerald-400" />}
        label="Sandbox"
        value="Can run sandboxed projects"
        valueClass="text-emerald-400"
      />
    )
  }
  return (
    <div className="space-y-1">
      <InfoRow icon={<Shield className="h-3.5 w-3.5" />} label="Sandbox" value="Not prepared" valueClass="text-muted-foreground" />
      <p className="pl-[7.875rem] text-xs text-muted-foreground">
        To run sandboxed projects here, run <code className="font-mono text-foreground">sudo meshploy install sandbox</code> on it.
      </p>
    </div>
  )
}

function InfoCard({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <ResourcePanel title={title}>{children}</ResourcePanel>
  )
}

function InfoRow({
  icon,
  label,
  value,
  mono,
  valueClass = "text-foreground",
}: {
  icon: React.ReactNode
  label: string
  value: string
  mono?: boolean
  valueClass?: string
}) {
  return (
    <div className="flex items-center gap-2">
      <span className="text-muted-foreground shrink-0">{icon}</span>
      <span className="text-xs text-muted-foreground w-24 shrink-0">{label}</span>
      <span className={`text-xs ${mono ? "font-mono" : ""} ${valueClass} truncate`}>{value}</span>
    </div>
  )
}
