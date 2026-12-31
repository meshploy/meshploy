import { createFileRoute, Link, useNavigate } from "@tanstack/react-router"
import { useEffect } from "react"
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query"
import {
  Cpu,
  HardDrive,
  MemoryStick,
  Network,
  Copy,
  Eye,
  EyeOff,
  RefreshCw,
  Terminal,
  Bot,
  Check,
  Loader2,
  ShieldAlert,
} from "lucide-react"
import { useState } from "react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog"
import { Switch } from "@/components/ui/switch"
import { nodes as nodesApi, cluster as clusterApi, toNode, ApiError } from "@/lib/api"
import type { MeshHealth, MeshRelay, OrphanWorkload } from "@/lib/api/cluster"
import type { MeshRole } from "@/types"
import { AllowPhone } from "@/components/nodes/allow-phone"
import { usePhoneAllowance } from "@/components/nodes/use-phone-allowance"
import { RolePicker } from "@/components/nodes/role-picker"
import { NODE_ROLES } from "@/components/nodes/node-roles"
import { SegmentedControl } from "@/components/ui/segmented-control"
import { formatRelativeTime } from "@/lib/utils"
import { MeshGraph } from "@/routes/_app/index"
import { useAuthStore } from "@/store/auth-store"
import { HelpButton } from "@/help/help-button"
import { useOrgStore, useOrgRole } from "@/store/org-store"
import { ResourcePanel } from "@/components/layout/resource-workbench"

export const Route = createFileRoute("/_app/cluster/")({
  component: ClusterPage,
})

// MeshHealthBanner warns when the control plane cannot reach Headscale. Without
// it the failure is invisible: node liveness simply freezes at its last known
// value and every screen keeps presenting that stale value as current.
function MeshHealthBanner({ health }: { health?: MeshHealth }) {
  if (!health || !health.configured || !health.checked || health.healthy) return null

  const lastOK = health.last_success_at ? new Date(health.last_success_at) : null
  return (
    <div className="flex items-start gap-2.5 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2.5">
      <ShieldAlert className="h-4 w-4 text-destructive shrink-0 mt-0.5" />
      <div className="space-y-1 min-w-0">
        <p className="text-xs font-medium text-destructive">
          {health.unauthorized
            ? "Headscale rejected the control plane's API key"
            : "Control plane cannot reach Headscale"}
        </p>
        <p className="text-xs text-muted-foreground">
          Mesh status below is stale{lastOK ? ` — last confirmed ${formatRelativeTime(lastOK)}` : ""}.
          Node online/offline changes are not being detected.
          {health.unauthorized && (
            <>
              {" "}Mint a new key and set <code className="text-[11px]">HEADSCALE_API_KEY</code>:{" "}
              <code className="text-[11px]">headscale apikeys create -e 3650d</code>
            </>
          )}
        </p>
        {health.last_error && (
          <p className="text-[11px] text-muted-foreground/70 font-mono truncate">{health.last_error}</p>
        )}
      </div>
    </div>
  )
}

function ClusterPage() {
  const role = useOrgRole()
  const navigate = useNavigate()
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)

  useEffect(() => {
    if (role === "member") navigate({ to: "/" })
  }, [role, navigate])

  const { data: rawNodes = [] } = useQuery({
    queryKey: ["nodes", orgId],
    queryFn: () => nodesApi.list(orgId!, token),
    enabled: !!orgId,
  })

  const { data: orphanData } = useQuery({
    queryKey: ["cluster-orphans", orgId],
    queryFn: () => clusterApi.listOrphans(orgId!, token),
    enabled: !!orgId,
    refetchInterval: 60_000,
  })
  const orphans = orphanData?.orphans ?? []
  const qc = useQueryClient()
  const [removeTarget, setRemoveTarget] = useState<OrphanWorkload | null>(null)
  const [removeData, setRemoveData] = useState(false)

  const removeOrphan = useMutation({
    mutationFn: () =>
      clusterApi.deleteOrphan(orgId!, removeTarget!.namespace, removeTarget!.name, removeData, token),
    onSuccess: () => {
      setRemoveTarget(null)
      qc.invalidateQueries({ queryKey: ["cluster-orphans", orgId] })
    },
  })

  const { data: meshHealth } = useQuery({
    queryKey: ["mesh-health", orgId],
    queryFn: () => clusterApi.getMeshHealth(orgId!, token),
    enabled: !!orgId,
    refetchInterval: 60_000,
  })

  // Every machine on the mesh; the cluster is the ones Kubernetes runs on.
  const machines = rawNodes.map(toNode)
  const machinesOnline = machines.filter((n) => n.status === "online")
  const meshOnly = machines.filter((n) => n.meshRole === "mesh")
  const clusterNodes = machines.filter((n) => n.k8sMember)
  const online = clusterNodes.filter((n) => n.status === "online")
  const servers = clusterNodes.filter((n) => n.k3sRole === "server")
  const agents = clusterNodes.filter((n) => n.k3sRole === "agent")

  const totalCPU = clusterNodes.reduce((s, n) => s + n.cpuCores, 0)
  const totalMemGB = clusterNodes.reduce((s, n) => s + n.memoryGB, 0)
  const totalDiskGB = clusterNodes.reduce((s, n) => s + n.diskGB, 0)
  const onlineCPU = online.reduce((s, n) => s + n.cpuCores, 0)
  const onlineMemGB = online.reduce((s, n) => s + n.memoryGB, 0)

  const versionMap = new Map<string, number>()
  clusterNodes.forEach((n) => {
    if (n.k3sVersion) versionMap.set(n.k3sVersion, (versionMap.get(n.k3sVersion) ?? 0) + 1)
  })

  // Find latest version to mark others outdated
  const versions = Array.from(versionMap.keys()).sort().reverse()
  const latestVersion = versions[0] ?? ""

  return (
    <div className="console-page cluster-workspace p-6 space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight flex items-center gap-2" aria-labelledby="page-title"><span id="page-title">Mesh</span><HelpButton topic="nodes" label="How nodes and the mesh work" /></h1>
        <p className="text-sm text-muted-foreground mt-0.5">Every machine on your private network, and the cluster that runs your apps across some of them</p>
      </div>

      <MeshHealthBanner health={meshHealth} />

      <Dialog open={Boolean(removeTarget)} onOpenChange={(o) => !o && setRemoveTarget(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove this workload?</DialogTitle>
            <DialogDescription>
              <span className="font-mono text-foreground">
                {removeTarget?.namespace}/{removeTarget?.name}
              </span>{" "}
              is running in the cluster with no service behind it. Removing it deletes the
              deployment and its services. It is checked again first — if a service has since
              claimed this name, nothing is removed.
            </DialogDescription>
          </DialogHeader>

          {removeTarget?.has_pvc && (
            <div className="flex items-start justify-between gap-4 rounded-lg border border-destructive/30 bg-destructive/5 p-3">
              <div className="space-y-0.5">
                <p className="text-xs font-medium text-destructive">Also delete its data</p>
                <p className="text-[11px] text-muted-foreground/70">
                  This workload has a volume claim. Left alone the data survives and can be
                  reattached; deleted, it is gone. Removing the workload does not touch it unless
                  you say so here.
                </p>
              </div>
              <Switch checked={removeData} onCheckedChange={(v) => setRemoveData(Boolean(v))} />
            </div>
          )}

          {removeOrphan.isError && (
            <p className="text-xs text-destructive">{(removeOrphan.error as Error).message}</p>
          )}

          <DialogFooter>
            <Button variant="outline" size="sm" onClick={() => setRemoveTarget(null)}>
              Cancel
            </Button>
            <Button
              variant="destructive"
              size="sm"
              className="gap-1.5"
              onClick={() => removeOrphan.mutate()}
              disabled={removeOrphan.isPending}
            >
              {removeOrphan.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              Remove
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {orphans.length > 0 && (
        <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 overflow-hidden">
          <div className="px-4 py-3 border-b border-amber-500/20 flex items-start gap-2.5">
            <ShieldAlert className="h-4 w-4 text-amber-400 shrink-0 mt-0.5" />
            <div>
              <p className="text-xs font-medium text-amber-400">
                {orphans.length} workload{orphans.length === 1 ? "" : "s"} with no service behind{" "}
                {orphans.length === 1 ? "it" : "them"}
              </p>
              <p className="text-[11px] text-muted-foreground/70 mt-0.5">
                Running in the cluster but absent from meshploy — left by a delete that could not
                reach the cluster, a rename from before renames moved the workload, or a change made
                with kubectl. They still hold memory on their node. Remove one once you have
                confirmed what it is.
              </p>
            </div>
          </div>
          <div className="divide-y divide-amber-500/10">
            {orphans.map((o) => (
              <div key={`${o.namespace}/${o.name}`} className="px-4 py-2.5 flex items-center gap-3">
                <code className="text-xs font-mono text-foreground flex-1 min-w-0 truncate">
                  {o.namespace}/{o.name}
                </code>
                {o.has_pvc && (
                  <Badge variant="secondary" className="text-[11px] px-1.5 py-0 h-4 shrink-0">
                    has data
                  </Badge>
                )}
                <span className="text-[11px] text-muted-foreground/60 shrink-0">
                  {o.ready}/{o.replicas} ready · {o.age_days}d old
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 px-2 text-[11px] text-muted-foreground hover:text-destructive shrink-0"
                  onClick={() => { setRemoveTarget(o); setRemoveData(false) }}
                >
                  Remove
                </Button>
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="grid gap-3 grid-cols-2 lg:grid-cols-4">
        <StatCard
          icon={<Network className="h-4 w-4" />}
          label="Machines"
          value={machines.length === 0 ? "0" : `${machinesOnline.length}/${machines.length}`}
          sub={machines.length ? `online · ${clusterNodes.length} in the cluster${meshOnly.length ? `, ${meshOnly.length} mesh only` : ""}` : "none yet"}
          accent={machines.length > 0 && machinesOnline.length < machines.length ? "warn" : undefined}
        />
        <StatCard icon={<Cpu className="h-4 w-4" />} label="Cluster CPU" value={onlineCPU ? `${onlineCPU} cores` : "—"} sub={totalCPU ? `${totalCPU} total` : "no cluster nodes"} />
        <StatCard icon={<MemoryStick className="h-4 w-4" />} label="Cluster memory" value={onlineMemGB ? `${onlineMemGB.toFixed(1)} GB` : "—"} sub={totalMemGB ? `${totalMemGB.toFixed(1)} GB total` : "no cluster nodes"} />
        <StatCard icon={<HardDrive className="h-4 w-4" />} label="Cluster disk" value={totalDiskGB ? `${totalDiskGB.toFixed(0)} GB` : "—"} sub={clusterNodes.length ? `across ${clusterNodes.length} ${clusterNodes.length === 1 ? "node" : "nodes"}` : "no cluster nodes"} />
      </div>

      <div className="grid gap-6 xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        {/* Network: the gateway and the machines around it */}
        <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
          <div className="px-4 py-3 border-b border-border/40 bg-muted/20 flex items-center justify-between">
            <p className="text-sm font-semibold text-foreground">Network</p>
            <Badge variant="secondary" className="text-[11px] px-1.5 py-0 h-4.5">WireGuard</Badge>
          </div>
          <div className="p-4">
            <MeshGraph nodes={machines} height={260} />
            {meshOnly.length > 0 && (
              <p className="mt-2 flex items-center justify-center gap-4 text-[11px] text-muted-foreground">
                <span className="flex items-center gap-1.5"><span className="size-2.5 rounded-full border border-border" />In the cluster</span>
                <span className="flex items-center gap-1.5"><span className="size-2.5 rounded-full border border-dashed border-muted-foreground" />Mesh only</span>
              </p>
            )}
          </div>
        </div>

        <div className="space-y-4">
          {/* Role breakdown */}
          <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
            <div className="px-4 py-3 border-b border-border/40 bg-muted/20">
              <p className="text-sm font-semibold text-foreground">Cluster roles</p>
            </div>
            <div className="p-4 space-y-3">
              <RoleBar label="Control plane" count={servers.length} total={clusterNodes.length} color="bg-primary" />
              <RoleBar label="Worker agents" count={agents.length} total={clusterNodes.length} color="bg-primary/40" />
            </div>
          </div>

          {meshHealth?.relay && <RelaysPanel relay={meshHealth.relay} />}

          {/* K3s versions */}
          {versionMap.size > 0 && (
            <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
              <div className="px-4 py-3 border-b border-border/40 bg-muted/20">
                <p className="text-sm font-semibold text-foreground">K3s versions</p>
              </div>
              <div className="divide-y divide-border/30">
                {Array.from(versionMap.entries()).map(([ver, count]) => (
                  <div key={ver} className="flex items-center justify-between px-4 py-3">
                    <code className="text-xs font-mono text-foreground">{ver}</code>
                    <div className="flex items-center gap-2">
                      <span className="text-xs text-muted-foreground">{count} {count === 1 ? "node" : "nodes"}</span>
                      {ver !== latestVersion && (
                        <Badge variant="secondary" className="text-[11px] px-1.5 py-0 h-4.5">outdated</Badge>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </div>

      <ResourcePanel title="Who reaches what" description="Rules, what each machine reaches, and the policy the mesh is given are on the Access page.">
        <Link to="/access" className="text-sm text-primary hover:underline">Open Access</Link>
      </ResourcePanel>

      {/* Tokens row. Adding a node is the path with a command worth reading, so
          it gets the width; the two beside it are the by-hand fallbacks. */}
      <div className="grid gap-4 lg:grid-cols-3">
        {/* min-w-0 on both: a grid item defaults to min-width:auto, so one long
            unbreakable token in a panel widens the whole row and pushes the
            page sideways on a narrow screen. */}
        <div className="lg:col-span-2 min-w-0">
          <ProvisioningTokensPanel />
        </div>
        <div className="space-y-4 min-w-0">
          <HeadscalePreAuthKeyPanel />
          <K3sJoinTokenPanel />
        </div>
      </div>
    </div>
  )
}

// ─── Provisioning tokens panel ────────────────────────────────────────────────

const MESH_API_URL = "http://100.64.0.1:4000"

/**
 * Where this gateway's API answers from outside the mesh.
 *
 * Read from the address the console is being served on rather than from an
 * endpoint: accurate by construction, and it is the same host the machine
 * running the install command will fetch the script from. On a dev server it
 * has no useful answer, so the command falls back to naming the placeholder.
 */
function gatewayAPIBase(): string {
  if (typeof window === "undefined") return "https://api.your-domain"
  const host = window.location.hostname
  if (host === "localhost" || host === "127.0.0.1") return "https://api.your-domain"
  return "https://api." + (host.startsWith("console.") ? host.slice("console.".length) : host)
}


type JoinOS = "linux" | "darwin" | "windows" | "phone"

const JOIN_OS_OPTIONS: { value: JoinOS; label: string }[] = [
  { value: "linux", label: "Linux" },
  { value: "darwin", label: "macOS" },
  { value: "windows", label: "Windows" },
  { value: "phone", label: "Phone" },
]

/**
 * The agent prompt for a Mac or a Windows machine.
 *
 * Unlike the Linux one it is not about reaching a server over SSH: these are
 * usually the machine the agent is already running on, a laptop or a desktop
 * with a GPU. What it has to get right is elevation, which an agent cannot
 * grant itself, and not joining a machine twice.
 */
function localJoinPrompt(os: "darwin" | "windows", command: string): string {
  const mac = os === "darwin"
  const conf = mac ? "/etc/meshploy/node.conf" : "$env:ProgramData\\Meshploy\\node.conf"
  return [
    `# Join this ${mac ? "Mac" : "Windows machine"} to my Meshploy mesh`,
    ``,
    `Join the machine you are running on to my Meshploy mesh as a **mesh-only**`,
    `node: it joins the WireGuard mesh so my routes can reach its ports, and`,
    `nothing is scheduled on it. If I meant a different machine, stop and ask.`,
    ``,
    `## Check it is not already joined`,
    ``,
    mac ? `  ls /etc/meshploy/node.conf` : `  Test-Path "$env:ProgramData\\Meshploy\\node.conf"`,
    ``,
    `If ${conf} exists, this machine is already a Meshploy node. Stop and`,
    `tell me: running this again would register it a second time.`,
    ``,
    `## Get my approval`,
    ``,
    `Show me this and wait for a yes:`,
    ``,
    `  Machine:  this one (${mac ? "scutil --get LocalHostName" : "$env:COMPUTERNAME"})`,
    `  Role:     mesh only`,
    `  Installs: Tailscale${mac ? " (from Homebrew, unless the Tailscale app is there)" : ""}, joins my WireGuard mesh${mac ? ", node_exporter for metrics" : ""}`,
    `  Needs:    ${mac ? "sudo" : "an Administrator PowerShell"} and outbound internet`,
    ``,
    `## Run it`,
    ``,
    `  ${command}`,
    ``,
    mac
      ? `It needs sudo. If you cannot enter my password, give me the command to run`
      : `It must run in an Administrator PowerShell. If yours is not one, give me the`,
    mac ? `myself instead of trying to work around it.` : `command to run myself instead of trying to work around it.`,
    ``,
    `## Then check it worked`,
    ``,
    mac ? `  cat /etc/meshploy/node.conf; tailscale ip -4` : `  Get-Content "$env:ProgramData\\Meshploy\\node.conf"; & "$env:ProgramFiles\\Tailscale\\tailscale.exe" ip -4`,
    ``,
    `Tell me the node's name and its mesh IP. If I have the meshploy CLI or`,
    `MCP tools available to you, list my nodes and confirm it shows online.`,
    ``,
    `## If it fails`,
    ``,
    `- "The gateway refused this token": it is spent or expired. Do not retry;`,
    `  ask me for a fresh command from the console.`,
    `- Anything else: show me the output and stop. Do not re-run it.`,
    ``,
    `## Rules`,
    ``,
    `- The token above is single-use and expires within the hour. Do not echo`,
    `  it back, write it to a file, or put it in a commit.`,
    `- Do not change anything else on the machine${mac ? "" : ", including firewall rules"}.`,
  ].join("\n")
}

function ProvisioningTokensPanel() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const [provToken, setProvToken] = useState("")
  const [visible, setVisible] = useState(false)
  const [copiedField, setCopiedField] = useState<string | null>(null)

  const [error, setError] = useState<string | null>(null)
  // What the machine becomes. Decided here, so the machine is asked nothing.
  const [role, setRole] = useState<MeshRole>("workload_builder")
  const [staleRole, setStaleRole] = useState(false)
  // Only a mesh-only node can be something other than Linux, so the choice
  // appears with that role. It needs no new token: the role is what is minted
  // into one, and a mesh-only token joins any of the three.
  const [joinOS, setJoinOS] = useState<JoinOS>("linux")
  const os: JoinOS = role === "mesh" ? joinOS : "linux"
  const phone = usePhoneAllowance(orgId, token, os === "phone")

  // The role is minted into the token, so a token already on screen was made
  // for the role that was chosen at the time. Changing the choice afterwards
  // does not change that token, and leaving it there would show a command that
  // quietly does something else - so the token goes and says why.
  const pickRole = (next: MeshRole) => {
    if (next === role) return
    setRole(next)
    if (provToken) {
      setProvToken("")
      setStaleRole(true)
    }
  }

  const { mutate: generate, isPending: generating } = useMutation({
    mutationFn: () =>
      nodesApi.createProvisioningToken(orgId!, NODE_ROLES.find((r) => r.value === role)!.label, null, token, role),
    onSuccess: (res) => {
      setProvToken(res.token)
      setVisible(true)
      setError(null)
      setStaleRole(false)
    },
    // Without this a failure is silent: the spinner stops and no token appears,
    // which reads as the button doing nothing.
    onError: (e) =>
      setError(e instanceof ApiError ? e.detail : "Could not generate a token."),
  })

  const copy = async (text: string, field: string) => {
    await navigator.clipboard.writeText(text)
    setCopiedField(field)
    setTimeout(() => setCopiedField(null), 2000)
  }

  // One command, and the only thing in it is the token. The script is fetched
  // from this gateway on purpose: it is where the machine learns which Meshploy
  // it is joining, and it is the version that matches the server being joined.
  const apiBase = gatewayAPIBase()
  const curlCommand = !provToken
    ? ""
    : os === "darwin"
      ? `curl -fsSL ${apiBase}/join/macos.sh | sudo bash -s -- --token=${provToken}`
      : os === "windows"
        ? `& ([scriptblock]::Create((irm ${apiBase}/join/windows.ps1))) -Token ${provToken}`
        : `curl -fsSL ${apiBase}/install.sh | sudo sh -s -- --token=${provToken}`

  // The same install, handed to an agent instead of a terminal.
  //
  // Longer than the command because an agent needs what a person supplies by
  // being present: which machine, whether it is already spoken for, permission
  // before changing it, and what to do when something goes wrong. It is also a
  // task with a live credential in it, so it says so.
  const roleName = NODE_ROLES.find((r) => r.value === role)!.label.toLowerCase()
  const agentPrompt = !provToken
    ? ""
    : os === "darwin" || os === "windows"
      ? localJoinPrompt(os, curlCommand)
      : [
        `# Add a machine to my Meshploy cluster`,
        ``,
        `Join a Linux server to my Meshploy mesh as a node for **${roleName}**.`,
        ``,
        `## Work out how to reach the machine`,
        ``,
        `Look before you ask. Read my SSH config for hosts I already have:`,
        ``,
        `  grep -iE '^host ' ~/.ssh/config 2>/dev/null`,
        ``,
        `Then ask me one question, not four. If that listed candidates, show`,
        `them and ask which one this is, or whether it is a machine not in`,
        `there. If it listed nothing, ask for the address, the user, and the`,
        `port and key if they are not the defaults.`,
        ``,
        `The user is root unless I say otherwise. Check it works without`,
        `anything being typed, and stop if it does not:`,
        ``,
        `  ssh -o BatchMode=yes -o ConnectTimeout=8 <host> 'hostname; id -u'`,
        ``,
        `BatchMode is not optional: without it a server that wants a password`,
        `leaves the command waiting for input you cannot give, which looks to me`,
        `like you are still working. If it fails, do not ask me for a password`,
        `and do not use sshpass - tell me, and I will fix the access.`,
        ``,
        `If id -u was not 0, check that account can become root silently with`,
        `\`sudo -n true\`, and stop and tell me if it cannot.`,
        ``,
        `## Check it is not already spoken for`,
        ``,
        ``,
        `  ssh <host> 'ls /etc/meshploy/node.conf 2>/dev/null; command -v tailscale; systemctl is-active k3s k3s-agent 2>/dev/null'`,
        ``,
        `If /etc/meshploy/node.conf exists, this machine is already a Meshploy`,
        `node. Stop and tell me - re-running would register it a second time.`,
        `If it is running something else you do not recognise, stop and ask.`,
        ``,
        `## Get my approval`,
        ``,
        `Show me this and wait for a yes:`,
        ``,
        `  Machine:  <host>`,
        `  Role:     ${roleName}`,
        `  Installs: Tailscale, joins my WireGuard mesh${role === "mesh" ? "" : ", joins the k3s cluster"}`,
        `  Needs:    root (sudo) and outbound internet`,
        ``,
        `## Run it`,
        ``,
        `  ${curlCommand}`,
        ``,
        `It takes a few minutes and prints its progress. Let it finish rather`,
        `than assuming it hung.`,
        ``,
        `## Then check it worked`,
        ``,
        `  ssh <host> 'cat /etc/meshploy/node.conf; tailscale ip -4${role === "mesh" ? "" : "; systemctl is-active k3s-agent"}'`,
        ``,
        `Tell me the node's name and its mesh IP. If I have the meshploy CLI or`,
        `MCP tools available to you, list my nodes and confirm it shows online.`,
        ``,
        `## If it fails`,
        ``,
        `- "The gateway refused this provisioning token": the token is spent or`,
        `  expired. Do not retry - ask me for a fresh one from the console.`,
        `- Cannot reach the gateway: check the machine has outbound HTTPS, then`,
        `  tell me. Do not edit firewall rules without asking.`,
        `- Anything else: show me the output and stop. Do not re-run the`,
        `  installer, and do not run it on another machine to see if it works.`,
        ``,
        `## Rules`,
        ``,
        `- The token above is single-use and expires within the hour. Do not echo`,
        `  it back, write it to a file, or put it in a commit.`,
        `- One machine only. The token will not work twice.`,
        `- Do not change anything else on the machine.`,
      ].join("\n")

  return (
    <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
      <div className="px-4 py-3 border-b border-border/40 bg-muted/20 flex items-center justify-between">
        <p className="text-sm font-semibold text-foreground">Add a node</p>
        {os === "phone" ? (
          <Button size="sm" variant="outline" className="h-7 text-xs gap-1.5" onClick={phone.send}
            disabled={!phone.userId || phone.allow.isPending || !orgId}>
            {phone.allow.isPending ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
            {phone.sent ? "Regenerate request" : "Allow a phone"}
          </Button>
        ) : (
          <Button
            size="sm"
            variant="outline"
            className="h-7 text-xs gap-1.5"
            onClick={() => generate()}
            // !orgId is required: this panel has no query to gate on, so nothing
            // else stops a click during the window before the org store hydrates
            // - which would POST to /orgs/undefined/provisioning-tokens.
            disabled={generating || !orgId}
          >
            {generating ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
            {provToken ? "New token" : "Generate token"}
          </Button>
        )}
      </div>

      <div className="p-4 space-y-4">
        <RolePicker value={role} onChange={pickRole} />
        {role === "mesh" && (
          <div className="space-y-2">
            <p className="text-xs text-muted-foreground font-medium">Operating system</p>
            <SegmentedControl value={joinOS} onValueChange={setJoinOS} options={JOIN_OS_OPTIONS} />
            {(joinOS === "darwin" || joinOS === "windows") && (
              <p className="text-[11px] text-muted-foreground/60">
                {joinOS === "darwin" ? "A Mac" : "A Windows machine"} can only be a mesh-only node: it
                joins the mesh, and routes reach its ports, but nothing is scheduled on it.
              </p>
            )}
          </div>
        )}
        {error && os !== "phone" && (
          <div className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2">
            <ShieldAlert className="h-3.5 w-3.5 text-destructive shrink-0 mt-0.5" />
            <p className="text-xs text-destructive">{error}</p>
          </div>
        )}
        {os === "phone" ? (
          <AllowPhone phone={phone} />
        ) : !provToken ? (
          <p className="text-sm text-muted-foreground">
            {staleRole
              ? "That token was made for the role you had chosen before. Generate another for this one."
              : "Generate a single-use token to get the install command."}
          </p>
        ) : (
          <>
            {/* One-time warning */}
            <div className="flex items-start gap-2 rounded-md border border-amber-500/20 bg-amber-500/5 px-3 py-2">
              <ShieldAlert className="h-3.5 w-3.5 text-amber-400 shrink-0 mt-0.5" />
              <p className="text-xs text-amber-300/90">
                Shown once - copy before leaving. Good for one machine, for an hour, and spent
                as soon as that machine registers.
              </p>
            </div>

            {/* Token display */}
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground font-medium">Provisioning token</p>
              <div className="flex items-center gap-2">
                <code className="flex-1 min-w-0 text-xs font-mono bg-muted/50 border border-border/40 rounded px-3 py-2 text-foreground overflow-hidden text-ellipsis whitespace-nowrap">
                  {visible ? provToken : "mprov-" + "•".repeat(64)}
                </code>
                <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => setVisible((v) => !v)}>
                  {visible ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                </Button>
                <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => copy(provToken, "token")}>
                  {copiedField === "token" ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                </Button>
              </div>
            </div>

            {/* Install command */}
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground font-medium">
                {os === "darwin"
                  ? "Run in Terminal on the Mac"
                  : os === "windows"
                    ? "Run in PowerShell, as Administrator"
                    : "Run on the worker machine"}
              </p>
              <div className="relative group">
                <div className="flex items-start gap-2 bg-muted/30 border border-border/40 rounded pl-3 pr-11 py-2.5">
                  <Terminal className="h-3.5 w-3.5 text-muted-foreground shrink-0 mt-0.5" />
                  <code className="text-xs font-mono text-foreground whitespace-pre-wrap break-all leading-relaxed">
                    {curlCommand}
                  </code>
                </div>
                <Button
                  size="icon"
                  variant="ghost"
                  className="absolute top-1.5 right-1.5 h-7 w-7 opacity-60 hover:opacity-100 focus-visible:opacity-100 transition-opacity"
                  onClick={() => copy(curlCommand.replace(/\\\n {2}/g, " "), "cmd")}
                >
                  {copiedField === "cmd" ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                </Button>
              </div>
              <p className="text-[11px] text-muted-foreground/60">
                Asks this gateway for its mesh credentials, then talks to it over WireGuard
                ({MESH_API_URL}). Nothing else to type.
                {os === "windows" &&
                  " Add -AllowPorts 11434 (or whichever ports it serves) to let the mesh through Windows Firewall."}
              </p>
            </div>

            {/* The same thing, for an agent rather than a terminal. Shown, not
                folded: it is one of the two ways to do this, and a way nobody
                opens is a way nobody knows about. */}
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground font-medium">Or hand it to an agent</p>
              <div className="relative group">
                {/* Capped and scrolling: it is a page of instructions, and a
                    panel that grows to fit it buries everything below. */}
                <div className="flex items-start gap-2 bg-muted/30 border border-border/40 rounded pl-3 pr-11 py-2.5 max-h-64 overflow-y-auto">
                  <Bot className="h-3.5 w-3.5 text-muted-foreground shrink-0 mt-0.5 sticky top-0" />
                  <code className="text-xs font-mono text-muted-foreground whitespace-pre-wrap break-words leading-relaxed">
                    {agentPrompt}
                  </code>
                </div>
                <Button
                  size="icon"
                  variant="ghost"
                  className="absolute top-1.5 right-1.5 h-7 w-7 opacity-60 hover:opacity-100 focus-visible:opacity-100 transition-opacity"
                  onClick={() => copy(agentPrompt, "prompt")}
                >
                  {copiedField === "prompt" ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                </Button>
              </div>
              <p className="text-[11px] text-muted-foreground/60">
                Paste into Claude Code, Codex or your own agent, and replace &lt;host&gt;. The prompt
                carries the token, so it lands in that agent&rsquo;s history - which is why the token
                is single-use and expires.
              </p>
            </div>
          </>
        )}
      </div>
    </div>
  )
}

// ─── Headscale preauth key panel ─────────────────────────────────────────────

function HeadscalePreAuthKeyPanel() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const queryClient = useQueryClient()
  const [visible, setVisible] = useState(false)
  const [copiedField, setCopiedField] = useState<string | null>(null)

  const { data, isLoading } = useQuery({
    queryKey: ["headscale-preauth-key", orgId],
    queryFn: () => clusterApi.getHeadscalePreAuthKey(orgId!, token),
    enabled: !!orgId,
  })

  const { mutate: generate, isPending: generating } = useMutation({
    mutationFn: () => clusterApi.createHeadscalePreAuthKey(orgId!, token),
    onSuccess: (res) => {
      setVisible(true)
      queryClient.setQueryData(["headscale-preauth-key", orgId], {
        has_active_key: true,
        key: res.key,
        headscale_url: res.headscale_url,
      })
    },
  })

  const copy = async (text: string, field: string) => {
    await navigator.clipboard.writeText(text)
    setCopiedField(field)
    setTimeout(() => setCopiedField(null), 2000)
  }

  const headscaleUrl = data?.headscale_url || ""
  // activeKey: populated from stored key (GET) or freshly generated key (POST via setQueryData)
  const activeKey = data?.key || ""

  // Headscale not configured - GET returns empty headscale_url
  const unavailable = !isLoading && !headscaleUrl

  const tailscaleCmd = activeKey
    ? `tailscale up \\\n  --login-server="${headscaleUrl}" \\\n  --authkey="${activeKey}" \\\n  --force-reauth`
    : ""

  return (
    <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
      <div className="px-4 py-3 border-b border-border/40 bg-muted/20 flex items-center justify-between">
        <p className="text-sm font-semibold text-foreground">Headscale preauth key</p>
        <Button
          size="sm"
          variant="outline"
          className="h-7 text-xs gap-1.5"
          onClick={() => generate()}
          // !orgId is required: the query above is disabled (not loading) until
          // the org resolves, so isLoading is false and the button would
          // otherwise POST to /orgs/undefined/...
          disabled={generating || isLoading || unavailable || !orgId}
        >
          {generating ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
          {activeKey ? "New key" : "Generate key"}
        </Button>
      </div>

      <div className="p-4 space-y-4">
        {isLoading ? (
          <div className="flex items-center gap-2 text-muted-foreground text-sm">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>Loading…</span>
          </div>
        ) : unavailable ? (
          <p className="text-sm text-muted-foreground">Headscale is not configured on this gateway.</p>
        ) : (
          <>
            {/* Headscale server URL - always visible so users can copy it during worker install */}
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground font-medium">Headscale server URL</p>
              <div className="flex items-center gap-2">
                <code className="flex-1 min-w-0 text-xs font-mono bg-muted/50 border border-border/40 rounded px-3 py-2 text-foreground overflow-hidden text-ellipsis whitespace-nowrap">
                  {headscaleUrl}
                </code>
                <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => copy(headscaleUrl, "url")}>
                  {copiedField === "url" ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                </Button>
              </div>
            </div>

            {activeKey ? (
              <>
                {/* Key display - shown whenever a valid stored key exists (survives page navigation) */}
                <div className="space-y-1.5">
                  <p className="text-xs text-muted-foreground font-medium">Preauth key</p>
                  <div className="flex items-center gap-2">
                    <code className="flex-1 min-w-0 text-xs font-mono bg-muted/50 border border-border/40 rounded px-3 py-2 text-foreground overflow-hidden text-ellipsis whitespace-nowrap">
                      {visible ? activeKey : "•".repeat(32)}
                    </code>
                    <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => setVisible((v) => !v)}>
                      {visible ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    </Button>
                    <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => copy(activeKey, "key")}>
                      {copiedField === "key" ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                    </Button>
                  </div>
                </div>

                {/* tailscale up command */}
                <div className="space-y-1.5">
                  <p className="text-xs text-muted-foreground font-medium">Run on the worker machine</p>
                  <div className="relative group">
                    <div className="flex items-start gap-2 bg-muted/30 border border-border/40 rounded pl-3 pr-11 py-2.5">
                      <Terminal className="h-3.5 w-3.5 text-muted-foreground shrink-0 mt-0.5" />
                      <code className="text-xs font-mono text-foreground whitespace-pre-wrap break-all leading-relaxed">
                        {tailscaleCmd}
                      </code>
                    </div>
                    <Button
                      size="icon"
                      variant="ghost"
                      className="absolute top-1.5 right-1.5 h-7 w-7 opacity-60 hover:opacity-100 focus-visible:opacity-100 transition-opacity"
                      onClick={() => copy(tailscaleCmd.replace(/\\\n {2}/g, " "), "cmd")}
                    >
                      {copiedField === "cmd" ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                    </Button>
                  </div>
                  <p className="text-[11px] text-muted-foreground/60">
                    Key is reusable and valid for 1 year. Click "New key" to rotate.
                  </p>
                </div>
              </>
            ) : (
              <p className="text-sm text-muted-foreground">
                Click <span className="text-foreground font-medium">Generate key</span> to create a reusable preauth key for worker installation.
              </p>
            )}
          </>
        )}
      </div>
    </div>
  )
}

// ─── K3s join token panel ─────────────────────────────────────────────────────

function K3sJoinTokenPanel() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const [visible, setVisible] = useState(false)
  const [copiedField, setCopiedField] = useState<string | null>(null)

  const { data, isLoading } = useQuery({
    queryKey: ["cluster-join-token", orgId],
    queryFn: () => clusterApi.getJoinToken(orgId!, token),
    enabled: !!orgId,
  })

  const k3sToken = data?.token ?? ""
  const serverUrl = data?.server_url ?? "https://100.64.0.1:6443"

  const copy = async (text: string, field: string) => {
    await navigator.clipboard.writeText(text)
    setCopiedField(field)
    setTimeout(() => setCopiedField(null), 2000)
  }

  // The server's own release: left to itself the installer takes the day's
  // stable, which may be newer than the server, and that is not supported.
  const versionLine = data?.k3s_version ? `  INSTALL_K3S_VERSION="${data.k3s_version}" \\\n` : ""
  const installCmd = k3sToken
    ? `curl -sfL https://get.k3s.io | \\\n${versionLine}  K3S_URL="${serverUrl}" \\\n  K3S_TOKEN="${k3sToken}" \\\n  sh -s - agent \\\n    --node-ip="$(tailscale ip -4)"`
    : ""

  return (
    <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
      <div className="px-4 py-3 border-b border-border/40 bg-muted/20">
        <p className="text-sm font-semibold text-foreground">K3s cluster join token</p>
      </div>

      <div className="p-4 space-y-4">
        {isLoading ? (
          <div className="flex items-center gap-2 text-muted-foreground text-sm">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>Loading…</span>
          </div>
        ) : !k3sToken ? (
          <p className="text-sm text-muted-foreground">
            K3s is not installed on the gateway yet. Run the master install script to set up the cluster control plane.
          </p>
        ) : (
          <>
            {/* Token display */}
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground font-medium">Node token</p>
              <div className="flex items-center gap-2">
                <code className="flex-1 min-w-0 text-xs font-mono bg-muted/50 border border-border/40 rounded px-3 py-2 text-foreground overflow-hidden text-ellipsis whitespace-nowrap">
                  {visible ? k3sToken : "K1" + "•".repeat(62)}
                </code>
                <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => setVisible((v) => !v)}>
                  {visible ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                </Button>
                <Button size="icon" variant="ghost" className="h-8 w-8 shrink-0" onClick={() => copy(k3sToken, "token")}>
                  {copiedField === "token" ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                </Button>
              </div>
            </div>

            {/* Install command */}
            <div className="space-y-1.5">
              <p className="text-xs text-muted-foreground font-medium">Join an existing node to the cluster</p>
              <div className="relative group">
                <div className="flex items-start gap-2 bg-muted/30 border border-border/40 rounded pl-3 pr-11 py-2.5">
                  <Terminal className="h-3.5 w-3.5 text-muted-foreground shrink-0 mt-0.5" />
                  <code className="text-xs font-mono text-foreground whitespace-pre-wrap break-all leading-relaxed">
                    {installCmd}
                  </code>
                </div>
                <Button
                  size="icon"
                  variant="ghost"
                  className="absolute top-1.5 right-1.5 h-7 w-7 opacity-60 hover:opacity-100 focus-visible:opacity-100 transition-opacity"
                  onClick={() => copy(installCmd.replace(/\\\n {2}/g, " "), "cmd")}
                >
                  {copiedField === "cmd" ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                </Button>
              </div>
              <p className="text-[11px] text-muted-foreground/60">
                Run on any mesh node. Requires the node to be on the WireGuard network first.
              </p>
            </div>
          </>
        )}
      </div>
    </div>
  )
}

// ─── Shared sub-components ────────────────────────────────────────────────────

function StatCard({ icon, label, value, sub, accent }: {
  icon: React.ReactNode
  label: string
  value: string
  sub: string
  accent?: "warn"
}) {
  return (
    <div className="cluster-metric quiet-surface rounded-xl border border-border/60 bg-card p-5 space-y-3">
      <div className="flex items-center gap-2 text-muted-foreground">{icon}<span className="text-xs font-medium">{label}</span></div>
      <p className={`text-2xl font-semibold tabular-nums ${accent === "warn" ? "text-amber-400" : "text-foreground"}`}>{value}</p>
      <p className="text-xs text-muted-foreground">{sub}</p>
    </div>
  )
}

const RELAYS: Record<MeshRelay, { label: string; detail: string }> = {
  tailscale: {
    label: "Tailscale's",
    detail: "Machines that cannot reach each other directly relay through Tailscale's public servers. The traffic stays encrypted end to end.",
  },
  own: {
    label: "This gateway, then Tailscale's",
    detail: "Machines that cannot reach each other directly relay through this gateway, which admits only machines on this mesh. Tailscale's relays stay as a fallback.",
  },
  "own-only": {
    label: "This gateway only",
    detail: "Machines that cannot reach each other directly relay through this gateway, which admits only machines on this mesh. Nothing is relayed anywhere else.",
  },
}

// RelaysPanel says which relays the mesh uses. Read-only: the server's
// operator chooses them with MESH_RELAY in the gateway's .env.
function RelaysPanel({ relay }: { relay: MeshRelay }) {
  const r = RELAYS[relay] ?? RELAYS.tailscale
  return (
    <div className="cluster-surface rounded-xl border border-border/60 overflow-hidden">
      <div className="px-4 py-3 border-b border-border/40 bg-muted/20 flex items-center justify-between">
        <p className="text-sm font-semibold text-foreground flex items-center gap-1">
          Relays
          <HelpButton topic="nodes" section="relays" label="How relays work" className="size-6" />
        </p>
        <Badge variant="secondary" className="text-[11px] px-1.5 py-0 h-4.5">{r.label}</Badge>
      </div>
      <div className="px-4 py-3">
        <p className="text-xs text-muted-foreground">{r.detail}</p>
      </div>
    </div>
  )
}

function RoleBar({ label, count, total, color }: { label: string; count: number; total: number; color: string }) {
  const pct = total > 0 ? Math.round((count / total) * 100) : 0
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between text-xs">
        <span className="text-muted-foreground">{label}</span>
        <span className="text-foreground font-medium tabular-nums">
          {count} <span className="text-muted-foreground font-normal">/ {total}</span>
        </span>
      </div>
      <div className="h-1.5 rounded-full bg-muted overflow-hidden">
        <div className={`h-full rounded-full ${color}`} style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}
