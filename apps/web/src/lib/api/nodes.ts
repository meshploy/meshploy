import type { Node, MeshRole } from "@/types"
import { apiFetch } from "./core"

/** One thing a machine may reach on the mesh; no ports means every port. */
export interface MeshReach {
  to: string
  ports?: number[]
  why: string
}

export interface MeshMachine {
  id: string
  name: string
  ip: string
  kind: "gateway" | "cluster" | "connected"
  owner_id?: string
  owner_name?: string
  everything: boolean
  reaches: MeshReach[]
}

/** The mesh's access policy as each machine sees it. Not enforced yet: today every machine reaches every other. */
export interface MeshAccess {
  enforced: boolean
  /** When Headscale was last given a policy, and why the last attempt failed. */
  applied_at?: string
  last_error?: string
  /** The server's owner may switch enforcing: it covers every organisation's machines. */
  can_enforce: boolean
  machines: MeshMachine[]
  /** Machines on the mesh Meshploy has no record of; the policy gives them nothing. */
  unknown: { name: string; ips: string[] }[]
  /** The Headscale policy that would be set, for the server's owner only. */
  policy?: string
}

/** A way to reach a service from a member's machine: NodePorts answer on every cluster machine, TCP routes on the gateway. */
export interface ReachPort {
  name: string
  port: number
  mesh_port: number
  on: "cluster" | "gateway"
}

export interface ServiceReach {
  service_id: string
  name: string
  database: boolean
  reach: boolean
  ports: ReachPort[]
  /** Its internal routes, which open with its ports. */
  routes?: string[]
}

/** A member granted a service or stack: whether their machines reach it on the mesh, and what that opens. */
export interface MemberReach {
  user_id: string
  reach: boolean
  /** False while the default decides: databases off, everything else on. */
  chosen: boolean
  services: ServiceReach[]
  machines: string[]
}

export interface ApiNode {
  id: string
  name: string
  tailscale_ip: string
  status: "online" | "offline"
  k3s_role: "server" | "agent"
  mesh_role: MeshRole
  /** What the machine runs. Anything but Linux is always a mesh-only node. */
  os?: "linux" | "darwin" | "windows" | "phone"
  k3s_version: string
  k3s_labels: Record<string, string>
  cpu_cores: number
  memory_gb: number
  disk_gb: number
  last_seen_at: string | null
  organization_id: string
  /** The person this machine acts as on the mesh; absent when it is the organisation's. */
  owner_id?: string
  /** Joined by itself, and no admin has looked at it yet. */
  needs_review?: boolean
  created_at: string
  updated_at: string
  // Headscale peer data (zeroed when Headscale is not configured)
  headscale_id: string
  headscale_online: boolean
  headscale_last_seen: string | null
  headscale_expiry: string | null
  headscale_tags: string[]
  headscale_user: string
  headscale_fqdn: string
  // K8s cluster membership
  k8s_member: boolean
  k8s_ready: boolean
  k8s_node_name: string
  /** The name given in the console, which MagicDNS follows; empty until given. `name` is the hostname, also the cluster's name for it. */
  display_name: string
  // Active project namespaces on this node
  active_projects: string[]
  // Public internet IP (gateway/server nodes only)
  public_ip: string
  // Set while a removal waits for Headscale to drop the node's peer
  removal_requested_at?: string | null
  removal_error?: string
}

export interface ApiNodeMetrics {
  cpu_total_seconds: number
  cpu_idle_seconds: number
  cpu_cores: number
  memory_total_bytes: number
  memory_available_bytes: number
  disk_total_bytes: number
  disk_avail_bytes: number
  net_rx_bytes: number
  net_tx_bytes: number
}

/** One container running on a node that Meshploy does not manage. */
export interface ApiHostContainer {
  id: string
  name: string
  image: string
  state: string
  status?: string
  health?: string
  restart_count?: number
  created_at?: string
  started_at?: string
  ports?: { host_ip?: string; host_port: number; port: number; protocol?: string }[]
  network_mode?: string
  bind_sources?: string[]
  volumes?: string[]
  compose_project?: string
  compose_service?: string
  swarm_service?: string
  memory_mb?: number
  cpu_percent?: number
  host_network: boolean
  group?: string
  kind: "compose" | "swarm" | "standalone"
}

export interface ApiHostContainerGroup {
  name: string
  kind: "compose" | "swarm"
  count: number
  running: number
  host_network: boolean
}

/** What else runs on a node. Available is false where there is no agent, no
 *  runtime or no report yet, and the console shows nothing rather than an
 *  empty list implying something is missing. */
export interface ApiHostContainers {
  available: boolean
  runtime?: string
  version?: string
  containers: ApiHostContainer[]
  groups: ApiHostContainerGroup[]
  checked_at?: string
  stats_at?: string
  stale: boolean
  mine: number
  error?: string
}

function parseTimestamp(s: string | null | undefined): Date | null {
  if (!s) return null
  const d = new Date(s)
  if (d.getFullYear() <= 1) return null
  return d
}

/** Nodes a service, database, job or volume can be pinned to: online cluster
 * members that accept workloads. The gateway does, by default; a builder-only
 * node is tainted so workloads never start there, and a mesh-only node is not
 * in the cluster at all. */
export function schedulableNodes(nodes: ApiNode[]): ApiNode[] {
  return nodes.filter((n) => n.k8s_member && n.status === "online" && n.mesh_role !== "builder" && n.mesh_role !== "mesh")
}

/**
 * The most CPU (millicores) and memory (bytes) one of these nodes has: the
 * largest a single pod on them can be given. Pass the node chosen for a
 * workload, or every node that could take it when it is auto-scheduled.
 * Undefined where no node reports it, so nothing is capped on a guess.
 */
export function nodeCapacity(nodes: (ApiNode | Node)[]): { cpuMillis?: number; memoryBytes?: number } {
  const cpu = Math.max(0, ...nodes.map((n) => ("cpu_cores" in n ? n.cpu_cores : n.cpuCores) || 0))
  const mem = Math.max(0, ...nodes.map((n) => ("memory_gb" in n ? n.memory_gb : n.memoryGB) || 0))
  return {
    cpuMillis: cpu > 0 ? Math.round(cpu * 1000) : undefined,
    memoryBytes: mem > 0 ? Math.round(mem * 1024 ** 3) : undefined,
  }
}

/** The second line of a node's card: its mesh IP, marked when it is the gateway. */
export function nodeCardSub(node: Node): string {
  return node.k3sRole === "server" ? `${node.tailscaleIP} · gateway` : node.tailscaleIP
}

/** What a node is called: its given name, else its hostname. */
export const nodeLabel = (n: { name: string; display_name?: string }) => n.display_name || n.name

export function toNode(n: ApiNode): Node {
  return {
    id: n.id,
    name: nodeLabel(n),
    tailscaleIP: n.tailscale_ip,
    removalRequestedAt: parseTimestamp(n.removal_requested_at ?? null),
    removalError: n.removal_error ?? "",
    status: n.status,
    k3sRole: n.k3s_role,
    meshRole: n.mesh_role ?? "workload_builder",
    k3sVersion: n.k3s_version,
    os: n.os ?? "linux",
    cpuCores: n.cpu_cores,
    memoryGB: n.memory_gb,
    diskGB: n.disk_gb,
    lastSeenAt: parseTimestamp(n.last_seen_at),
    organizationId: n.organization_id,
    ownerId: n.owner_id ?? null,
    needsReview: n.needs_review ?? false,
    createdAt: parseTimestamp(n.created_at),
    headscaleId: n.headscale_id,
    headscaleOnline: n.headscale_online,
    headscaleLastSeen: parseTimestamp(n.headscale_last_seen),
    headscaleExpiry: parseTimestamp(n.headscale_expiry),
    headscaleTags: n.headscale_tags ?? [],
    headscaleUser: n.headscale_user,
    headscaleFQDN: n.headscale_fqdn ?? "",
    k8sMember: n.k8s_member,
    k8sReady: n.k8s_ready,
    k8sNodeName: n.k8s_node_name,
    k3sLabels: n.k3s_labels ?? {},
    activeProjects: n.active_projects ?? [],
  }
}

export const nodes = {
  list: (orgId: string, token: string) =>
    apiFetch<ApiNode[]>(`/api/v1/orgs/${orgId}/nodes`, {}, token),

  get: (orgId: string, nodeId: string, token: string) =>
    apiFetch<ApiNode>(`/api/v1/orgs/${orgId}/nodes/${nodeId}`, {}, token),

  getMetrics: (orgId: string, nodeId: string, token: string) =>
    apiFetch<ApiNodeMetrics>(`/api/v1/orgs/${orgId}/nodes/${nodeId}/metrics`, {}, token),

  listContainers: (orgId: string, nodeId: string, token: string) =>
    apiFetch<ApiHostContainers>(`/api/v1/orgs/${orgId}/nodes/${nodeId}/containers`, {}, token),

  getRegistrationToken: (orgId: string, token: string) =>
    apiFetch<{ token: string }>(`/api/v1/orgs/${orgId}/node-registration-token`, {}, token),

  generateRegistrationToken: (orgId: string, token: string) =>
    apiFetch<{ token: string }>(
      `/api/v1/orgs/${orgId}/node-registration-token`,
      { method: "POST" },
      token
    ),

  /** Gives a machine to a person ("" for the organisation), whose access it then has on the mesh. */
  /** An admin has looked at a machine that joined by itself. */
  review: (orgId: string, nodeId: string, token: string) =>
    apiFetch<ApiNode>(`/api/v1/orgs/${orgId}/nodes/${nodeId}/reviewed`, { method: "POST" }, token),

  setOwner: (orgId: string, nodeId: string, ownerId: string, token: string) =>
    apiFetch<ApiNode>(`/api/v1/orgs/${orgId}/nodes/${nodeId}/owner`, { method: "PUT", body: JSON.stringify({ owner_id: ownerId }) }, token),

  meshReach: (orgId: string, resourceType: "service" | "stack", resourceId: string, token: string) =>
    apiFetch<MemberReach[]>(`/api/v1/orgs/${orgId}/mesh/reach?resource_type=${resourceType}&resource_id=${resourceId}`, {}, token),

  setMeshReach: (orgId: string, body: { user_id: string; resource_type: "service" | "stack" | "project"; resource_id: string; reach: boolean }, token: string) =>
    apiFetch<void>(`/api/v1/orgs/${orgId}/mesh/reach`, { method: "PUT", body: JSON.stringify(body) }, token),

  setMeshEnforced: (orgId: string, enforced: boolean, token: string) =>
    apiFetch<void>(`/api/v1/orgs/${orgId}/mesh/enforced`, { method: "PUT", body: JSON.stringify({ enforced }) }, token),

  /** What each machine on the mesh may reach, and why. */
  meshAccess: (orgId: string, token: string) => apiFetch<MeshAccess>(`/api/v1/orgs/${orgId}/mesh/access`, {}, token),

  update: (orgId: string, nodeId: string, body: { mesh_role?: MeshRole; display_name?: string }, token: string) =>
    apiFetch<ApiNode>(`/api/v1/orgs/${orgId}/nodes/${nodeId}`, { method: "PATCH", body: JSON.stringify(body) }, token),

  // removed is false while the removal waits for Headscale; an older server
  // answers 204, which means removed.
  delete: (orgId: string, nodeId: string, token: string) =>
    apiFetch<{ removed: boolean; error?: string } | undefined>(`/api/v1/orgs/${orgId}/nodes/${nodeId}`, { method: "DELETE" }, token),

  /** Remove the images no app on the node uses; on the gateway the registry
   *  is also asked to drop the layers of images it no longer lists. */
  freeSpace: (orgId: string, nodeId: string, token: string) =>
    apiFetch<{ images_removed: number; registry_cleanup: boolean }>(
      `/api/v1/orgs/${orgId}/nodes/${nodeId}/free-space`, { method: "POST" }, token),

  cancelRemoval: (orgId: string, nodeId: string, token: string) =>
    apiFetch<void>(`/api/v1/orgs/${orgId}/nodes/${nodeId}/cancel-removal`, { method: "POST" }, token),

  /** Let a person add one phone, until the time returned, by signing in on it. */
  allowPhone: (orgId: string, userId: string, token: string) =>
    apiFetch<{ expires_at: string }>(`/api/v1/orgs/${orgId}/phone-allowances`, { method: "POST", body: JSON.stringify({ user_id: userId }) }, token),

  /** Whether an admin allowed the caller a phone they have not added yet. */
  phoneAllowed: (token: string) => apiFetch<{ allowed: boolean }>("/api/v1/nodes/join-phone", {}, token),

  /** Add the caller's phone, with the key Tailscale's app opened the console with. */
  joinPhone: (key: string, token: string) =>
    apiFetch<{ name: string; tailscale_ip: string }>("/api/v1/nodes/join-phone", { method: "POST", body: JSON.stringify({ key }) }, token),

  /** Mint a single-use token. The role travels with it, so the machine running
   *  the install command is asked nothing at all. */
  createProvisioningToken: (
    orgId: string,
    label: string,
    expiresAt: string | null,
    token: string,
    meshRole?: MeshRole
  ) =>
    apiFetch<ProvisioningTokenCreated>(
      `/api/v1/orgs/${orgId}/node-provisioning-tokens`,
      {
        method: "POST",
        body: JSON.stringify({
          label,
          ...(expiresAt ? { expires_at: expiresAt } : {}),
          ...(meshRole ? { mesh_role: meshRole } : {}),
        }),
      },
      token
    ),
}

export interface ProvisioningTokenCreated {
  id: string
  organization_id: string
  label: string
  used_at: string | null
  expires_at: string | null
  created_at: string
  updated_at: string
  token: string // plaintext — shown once
}
