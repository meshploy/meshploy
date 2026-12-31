export type NodeStatus = "online" | "offline"
export type K3sRole = "server" | "agent"
/** completed: a service that runs once, whose last run finished. */
export type ServiceStatus = "running" | "stopped" | "deploying" | "failed" | "completed"
export type ServiceType = "application" | "database"
export type OrgRole = "owner" | "admin" | "member"
export type DeploymentStatus = "pending" | "running" | "success" | "failed"

export interface Org {
  id: string
  name: string
  slug: string
}

export interface OrgMember {
  id: string
  userId: string
  name: string
  email: string
  role: OrgRole
  joinedAt: Date
}

export type MeshRole = "workload_builder" | "workload" | "builder" | "mesh"

export interface Node {
  id: string
  name: string
  tailscaleIP: string
  removalRequestedAt?: Date | null // set while a removal waits for Headscale
  removalError?: string
  status: NodeStatus
  k3sRole: K3sRole
  meshRole: MeshRole
  k3sVersion: string
  os: string
  cpuCores: number
  memoryGB: number
  diskGB: number
  lastSeenAt: Date | null
  organizationId: string
  /** The person this machine acts as on the mesh; null when it is the organisation's. */
  ownerId?: string | null
  /** Joined by itself, and no admin has looked at it yet. */
  needsReview: boolean
  createdAt: Date | null
  // Headscale peer data
  headscaleId: string
  headscaleOnline: boolean
  headscaleLastSeen: Date | null
  headscaleExpiry: Date | null
  headscaleTags: string[]
  headscaleUser: string
  headscaleFQDN: string
  // K8s cluster membership
  k8sMember: boolean
  k8sReady: boolean
  k8sNodeName: string
  /** Live labels of its k3s node. */
  k3sLabels: Record<string, string>
  // Active project namespaces on this node
  activeProjects: string[]
}

export interface Project {
  id: string
  name: string
  slug: string
  organizationId: string
  servicesCount: number
  databasesCount: number
  routesCount: number
  variablesCount: number
  jobsCount: number
  stacksCount: number
  volumesCount: number
  configFilesCount: number
  modelsCount: number
  /** Environment levels below production, highest first. */
  levels: { id: string; name: string; level: number }[]
  createdAt: Date
}

export type JobStatus = "idle" | "pending" | "running" | "success" | "failed"
export type ConcurrencyPolicy = "Allow" | "Forbid" | "Replace"

export interface Job {
  id: string
  projectId: string
  nodeId: string | null
  name: string
  isCron: boolean
  image: string
  command: string
  schedule: string
  concurrencyPolicy: ConcurrencyPolicy
  historyLimit: number
  cpuRequest: string
  cpuLimit: string
  memoryRequest: string
  memoryLimit: string
  status: JobStatus
  lastRunAt: Date | null
  k8sName: string
  createdAt: Date
}

export interface JobRun {
  id: string
  jobId: string
  status: JobStatus
  startedAt: Date | null
  finishedAt: Date | null
  log: string
  k8sJobName: string
  createdAt: Date
}

export interface Service {
  id: string
  name: string
  projectId: string
  type: ServiceType
  status: ServiceStatus
  image: string
  replicas: number
  nodeId?: string
  createdAt: Date
}


export interface Deployment {
  id: string
  serviceId: string
  status: DeploymentStatus
  image: string
  deployedAt: Date
}

export interface GitIntegration {
  id: string
  name: string
  provider: "github" | "gitlab" | "gitea" | "bitbucket" | "generic"
  baseUrl?: string
  organizationId: string
  createdAt: Date
}

export interface RegistryIntegration {
  id: string
  name: string
  provider: "dockerhub" | "ghcr" | "ecr" | "generic"
  endpoint?: string
  username: string
  organizationId: string
  createdAt: Date
}

export interface StorageIntegration {
  id: string
  name: string
  provider: "s3" | "r2" | "minio"
  endpoint?: string
  bucket: string
  region?: string
  organizationId: string
  createdAt: Date
}

export interface NotificationChannel {
  id: string
  name: string
  type: "slack" | "webhook" | "email"
  events: string[]
  organizationId: string
  createdAt: Date
}

export type RouteZone = "public" | "internal" | "preview"

export interface Domain {
  id: string
  organizationId: string
  baseDomain: string
  internalSubdomain: string
  previewSubdomain: string
  verified: boolean
  createdAt: Date
}

export interface AppRoute {
  id: string
  hostname: string
  subdomain: string
  zone: RouteZone
  domainId: string | null
  targetIp: string
  targetPort: number
  projectId: string
  organizationId: string
}

export type TemplateCategory = "web" | "database" | "monitoring" | "messaging" | "storage" | "other"

export interface Template {
  id: string
  name: string
  description: string
  category: TemplateCategory
  icon: string
  compose: string
}
