// Fixed IDs for stable Playwright tests
export const DEMO_USER_ID = "00000000-0000-0000-0000-000000000002"
export const DEMO_ORG_ID = "00000000-0000-0000-0000-000000000001"
export const DEMO_PROJECT_ID = "00000000-0000-0000-0000-000000000003"
export const DEMO_NODE_GW = "00000000-0000-0000-0000-000000000004"
export const DEMO_NODE_W1 = "00000000-0000-0000-0000-000000000005"
export const DEMO_SVC_API = "00000000-0000-0000-0000-000000000006"
export const DEMO_SVC_WEB = "00000000-0000-0000-0000-000000000007"
export const DEMO_SVC_DB = "00000000-0000-0000-0000-000000000008"
export const DEMO_DEPLOYMENT_ID = "00000000-0000-0000-0000-000000000009"
export const DEMO_JOB_ID = "00000000-0000-0000-0000-00000000000a"
export const DEMO_VOLUME_ID = "00000000-0000-0000-0000-00000000000b"
export const DEMO_STACK_ID = "00000000-0000-0000-0000-00000000000c"
export const DEMO_ROUTE_ID = "00000000-0000-0000-0000-00000000000d"

// Built at runtime so btoa is available (browser context)
export const DEMO_TOKEN = (() => {
  const payload = btoa(JSON.stringify({ uid: DEMO_USER_ID, exp: 9999999999 }))
  return `eyJhbGciOiJub25lIn0.${payload}.`
})()

// The sample workspace is dated from the moment the demo loads, so its
// history always reads as recent.
const NOW_MS = Date.now()
export const DEMO_NOW = new Date(NOW_MS).toISOString()
const MIN = 60_000
const HOUR = 60 * MIN
const DAY = 24 * HOUR
/** A time relative to DEMO_NOW, in milliseconds (negative is the past). */
export const demoAt = (ms: number) => new Date(NOW_MS + ms).toISOString()

export const demoOrg = {
  id: DEMO_ORG_ID,
  name: "Demo Org",
  slug: "demo-org",
  runners_enabled: true,
  previews_enabled: true,
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
}

export const demoOrgMember = {
  id: "00000000-0000-0000-0000-000000000010",
  user_id: DEMO_USER_ID,
  role: "owner" as const,
  user_name: "Demo User",
  user_email: "demo@meshploy.com",
  totp_enabled: false,
}

// A member with a laptop on the mesh, granted one database: what the mesh
// access report has to show.
export const DEMO_MEMBER_ID = "00000000-0000-0000-0000-000000000011"
export const demoOrgMemberRavi = {
  id: "00000000-0000-0000-0000-000000000012",
  user_id: DEMO_MEMBER_ID,
  role: "member" as const,
  user_name: "ravi",
  user_email: "ravi@example.com",
  totp_enabled: true,
}

export const demoUser = {
  id: DEMO_USER_ID,
  username: "demo",
  email: "demo@meshploy.com",
  totp_enabled: false,
}

export const demoProject = {
  id: DEMO_PROJECT_ID,
  name: "Demo Project",
  slug: "demo-project",
  organization_id: DEMO_ORG_ID,
  services_count: 3,
  databases_count: 1,
  routes_count: 2,
  variables_count: 0,
  jobs_count: 1,
  stacks_count: 0,
  volumes_count: 1,
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
}

export const demoNodeGateway = {
  id: DEMO_NODE_GW,
  name: "gateway",
  organization_id: DEMO_ORG_ID,
  tailscale_ip: "100.64.0.1",
  status: "online",
  k3s_role: "server",
  mesh_role: "workload_builder",
  k3s_version: "v1.31.5+k3s1",
  os: "Ubuntu 24.04.2 LTS",
  cpu_cores: 4,
  memory_gb: 8,
  disk_gb: 80,
  last_seen_at: DEMO_NOW,
  headscale_id: "1",
  headscale_online: true,
  headscale_last_seen: DEMO_NOW,
  headscale_expiry: demoAt(190 * DAY),
  headscale_tags: ["tag:server"],
  headscale_user: "meshploy",
  headscale_fqdn: "gateway.meshploy.ts.net",
  k8s_member: true,
  k8s_ready: true,
  k8s_node_name: "gateway",
  // A build node carries the label the cluster schedules builds by.
  k3s_labels: { "meshploy.com/role": "builder" },
  active_projects: [DEMO_PROJECT_ID],
}

export const demoNodeWorker = {
  id: DEMO_NODE_W1,
  name: "worker-1",
  organization_id: DEMO_ORG_ID,
  tailscale_ip: "100.64.0.2",
  status: "online",
  k3s_role: "agent",
  mesh_role: "workload",
  k3s_version: "v1.31.5+k3s1",
  os: "Ubuntu 24.04.2 LTS",
  cpu_cores: 8,
  memory_gb: 16,
  disk_gb: 160,
  last_seen_at: DEMO_NOW,
  headscale_id: "2",
  headscale_online: true,
  headscale_last_seen: DEMO_NOW,
  headscale_expiry: demoAt(190 * DAY),
  headscale_tags: ["tag:worker"],
  headscale_user: "meshploy",
  headscale_fqdn: "worker-1.meshploy.ts.net",
  k8s_member: true,
  k8s_ready: true,
  k8s_node_name: "worker-1",
  active_projects: [DEMO_PROJECT_ID],
}

export const demoServiceApi = {
  id: DEMO_SVC_API,
  name: "api",
  project_id: DEMO_PROJECT_ID,
  node_id: DEMO_NODE_W1,
  stack_id: null,
  type: "application" as const,
  status: "running" as const,
  image: "ghcr.io/demo/api:latest",
  pull_registry_integration_id: null,
  ports: [
    { id: "p1", service_id: DEMO_SVC_API, name: "http", port: 4000, is_http: true, is_primary: true, is_public: false, node_port: 30001 },
  ],
  replicas: 2,
  cpu_request: "250m",
  cpu_limit: "500m",
  memory_request: "256Mi",
  memory_limit: "512Mi",
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
  deployed_at: DEMO_NOW,
}

export const demoServiceWeb = {
  id: DEMO_SVC_WEB,
  name: "web",
  // Its latest build failed; it still runs the one before.
  latest_deploy_failed: true,
  project_id: DEMO_PROJECT_ID,
  node_id: DEMO_NODE_W1,
  stack_id: null,
  type: "application" as const,
  status: "running" as const,
  image: "ghcr.io/demo/web:latest",
  pull_registry_integration_id: null,
  ports: [
    { id: "p2", service_id: DEMO_SVC_WEB, name: "http", port: 3000, is_http: true, is_primary: true, is_public: true, node_port: 30002 },
  ],
  replicas: 1,
  cpu_request: "100m",
  cpu_limit: "250m",
  memory_request: "128Mi",
  memory_limit: "256Mi",
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
  deployed_at: DEMO_NOW,
}

export const demoServiceDb = {
  id: DEMO_SVC_DB,
  name: "postgres",
  slug: "postgres",
  project_id: DEMO_PROJECT_ID,
  node_id: DEMO_NODE_W1,
  stack_id: null,
  type: "database" as const,
  status: "running" as const,
  image: "postgres:16",
  pull_registry_integration_id: null,
  ports: [
    { id: "p3", service_id: DEMO_SVC_DB, name: "postgres", port: 5432, is_http: false, is_primary: true, is_public: false, node_port: 30003 },
  ],
  replicas: 1,
  cpu_request: "500m",
  cpu_limit: "1000m",
  memory_request: "512Mi",
  memory_limit: "1Gi",
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
  deployed_at: DEMO_NOW,
}

export const demoDeployment = {
  id: DEMO_DEPLOYMENT_ID,
  service_id: DEMO_SVC_API,
  status: "success" as const,
  image: "ghcr.io/demo/api:abc1234",
  build_job_name: "build-api-abc1234",
  log: "Build successful\nPushed image\nDeployment complete",
  source: "build",
  source_branch: "main",
  source_commit: "abc1234",
  source_commit_message: "Rate-limit the login endpoint",
  // Older than the two weeks of history the workspace shows, so whatever
  // ran since is newer than it.
  deployed_at: demoAt(-20 * DAY),
  created_at: demoAt(-20 * DAY),
  updated_at: demoAt(-20 * DAY),
}

// Fixed ids so the demo's build config can point at a real integration, which
// is what makes the auto-deploy section show a provider's push webhook.
export const DEMO_GIT_GITHUB_ID = "00000000-0000-0000-0000-000000000050"
export const DEMO_GIT_GITLAB_ID = "00000000-0000-0000-0000-000000000051"
export const DEMO_GIT_BITBUCKET_ID = "00000000-0000-0000-0000-000000000052"

export const demoBuildConfig = {
  id: "00000000-0000-0000-0000-000000000020",
  service_id: DEMO_SVC_API,
  builder: "railpack" as const,
  git_repo: "https://github.com/demo/api",
  branch: "main",
  dockerfile_path: "Dockerfile",
  registry_integration_id: null,
  git_integration_id: DEMO_GIT_GITLAB_ID,
  builder_node: "",
  builder_cpu_request: "",
  builder_memory_request: "1Gi",
  last_built_image: "ghcr.io/demo/api:abc1234",
  last_built_at: DEMO_NOW,
  rollback_enabled: true,
  image_retention: 3,
  images_kept: 3,
  auto_deploy: true,
  watch_paths: [],
  deploy_token: "dtkn-demo",
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
}

export const demoJob = {
  id: DEMO_JOB_ID,
  project_id: DEMO_PROJECT_ID,
  node_id: null,
  name: "db-migrate",
  is_cron: false,
  image: "ghcr.io/demo/api:latest",
  command: "npm run db:migrate",
  schedule: "",
  concurrency_policy: "Forbid",
  history_limit: 10,
  cpu_request: "250m",
  cpu_limit: "500m",
  memory_request: "256Mi",
  memory_limit: "512Mi",
  env_vars: "",
  status: "idle",
  last_run_at: DEMO_NOW,
  k8s_name: "demo-project-db-migrate",
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
}

export const demoJobRun = {
  id: "00000000-0000-0000-0000-000000000021",
  job_id: DEMO_JOB_ID,
  status: "success",
  started_at: DEMO_NOW,
  finished_at: DEMO_NOW,
  log: "Running migrations...\nDone.",
  k8s_job_name: "demo-project-db-migrate-run-1",
  created_at: DEMO_NOW,
}

export const demoVolume = {
  id: DEMO_VOLUME_ID,
  project_id: DEMO_PROJECT_ID,
  name: "uploads",
  slug: "uploads",
  storage_gb: 10,
  status: "ready" as const,
  node_id: null,
  mounts: [],
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
}

export const demoStack = {
  id: DEMO_STACK_ID,
  project_id: DEMO_PROJECT_ID,
  name: "app-stack",
  spec: "version: '3'\nservices:\n  api:\n    image: ghcr.io/demo/api:latest\n",
  variables: {},
  status: "idle" as const,
  last_applied_at: DEMO_NOW,
  git_mode: "" as const,
  git_repo: "",
  git_branch: "",
  git_path: "",
  git_integration_id: null,
  git_last_synced_at: null,
  git_last_sync_sha: "",
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
}

export const demoRoute = {
  id: DEMO_ROUTE_ID,
  hostname: "api.demo.meshploy.app",
  subdomain: "api",
  zone: "public" as const,
  domain_id: null,
  published: true,
  published_changed_at: null,
  published_changed_by: null,
  project_id: DEMO_PROJECT_ID,
  organization_id: DEMO_ORG_ID,
  created_at: DEMO_NOW,
  updated_at: DEMO_NOW,
  targets: [
    {
      id: "00000000-0000-0000-0000-000000000022",
      route_id: DEMO_ROUTE_ID,
      service_id: DEMO_SVC_API,
      target_port: 4000,
      weight: 100,
    },
  ],
}

export const demoPods = [
  {
    name: "api-6d8f4b9c7-xk4np",
    phase: "Running",
    ready: true,
    restarts: 0,
    node_name: "worker-1",
    started_at: DEMO_NOW,
  },
  {
    name: "api-6d8f4b9c7-m2wrt",
    phase: "Running",
    ready: true,
    restarts: 1,
    node_name: "worker-1",
    started_at: DEMO_NOW,
  },
]

export const demoNodeMetrics = {
  cpu_percent: 24.5,
  memory_percent: 61.2,
  memory_used_mb: 4998,
  memory_total_mb: 8192,
  disk_used_gb: 22.4,
  disk_total_gb: 80,
  load_average: [0.85, 0.72, 0.68],
  network_rx_bytes: 1024 * 1024 * 120,
  network_tx_bytes: 1024 * 1024 * 45,
  uptime_seconds: 1209600,
}

// What else the demo gateway runs: a compose project, a container on the host's
// network, and a stopped one - the three shapes the section has to read well.
export const demoHostContainers = {
  available: true,
  runtime: "docker",
  version: "27.3.1",
  checked_at: DEMO_NOW,
  stats_at: DEMO_NOW,
  stale: false,
  mine: 7,
  containers: [
    {
      id: "c1a2b3c4d5e6",
      name: "monitoring-grafana-1",
      image: "grafana/grafana:11.2.0",
      state: "running",
      status: "Up 9 days",
      health: "healthy",
      restart_count: 0,
      created_at: demoAt(-9 * DAY - 48 * MIN),
      started_at: demoAt(-9 * DAY - 48 * MIN + 4000),
      ports: [{ host_ip: "127.0.0.1", host_port: 3001, port: 3000, protocol: "tcp" }],
      network_mode: "monitoring_default",
      volumes: ["monitoring_grafana-data"],
      compose_project: "monitoring",
      compose_service: "grafana",
      memory_mb: 142,
      cpu_percent: 1.4,
      host_network: false,
      group: "monitoring",
      kind: "compose" as const,
    },
    {
      id: "d2b3c4d5e6f7",
      name: "monitoring-prometheus-1",
      image: "prom/prometheus:v2.54.1",
      state: "running",
      status: "Up 9 days",
      restart_count: 2,
      created_at: demoAt(-9 * DAY - 48 * MIN),
      started_at: demoAt(-9 * DAY - 48 * MIN + 2000),
      ports: [{ host_ip: "127.0.0.1", host_port: 9090, port: 9090, protocol: "tcp" }],
      network_mode: "monitoring_default",
      bind_sources: ["/srv/monitoring/prometheus.yml"],
      volumes: ["monitoring_prom-data"],
      compose_project: "monitoring",
      compose_service: "prometheus",
      memory_mb: 388,
      cpu_percent: 3.1,
      host_network: false,
      group: "monitoring",
      kind: "compose" as const,
    },
    {
      id: "e3c4d5e6f7a8",
      name: "tailscale-exit",
      image: "tailscale/tailscale:v1.76.1",
      state: "running",
      status: "Up 3 weeks",
      restart_count: 0,
      created_at: demoAt(-23 * DAY + HOUR),
      started_at: demoAt(-23 * DAY + HOUR + 1000),
      network_mode: "host",
      bind_sources: ["/var/lib/tailscale"],
      memory_mb: 38,
      cpu_percent: 0.2,
      host_network: true,
      kind: "standalone" as const,
    },
    {
      id: "f4d5e6f7a8b9",
      name: "backup-runner",
      image: "restic/restic:0.17.1",
      state: "exited",
      status: "Exited (0) 6 hours ago",
      restart_count: 0,
      created_at: demoAt(-7 * HOUR),
      network_mode: "bridge",
      bind_sources: ["/srv/backups"],
      host_network: false,
      kind: "standalone" as const,
    },
  ],
  groups: [{ name: "monitoring", kind: "compose" as const, count: 2, running: 2, host_network: false }],
}

// The endpoints those containers and the host itself hold. Covers every shape
// the page has to read: a container's published port, a container on the host's
// network, a plain host process, one bound to loopback, one already routed, and
// a port nothing listens for because the runtime forwards it in the kernel.
export const demoDiscovery = {
  silent: [
    {
      node_id: DEMO_NODE_W1,
      name: "worker-1",
      reason: "the host agent runs on the gateway; this node reports nothing yet",
    },
  ],
  nodes: [
    {
      node_id: DEMO_NODE_GW,
      name: "gateway",
      mesh_ip: "100.64.0.1",
      gateway: true,
      runtime: "docker",
      version: "27.3.1",
      checked_at: DEMO_NOW,
      stale: false,
      hidden: 9,
      ignored: 0,
      containers: demoHostContainers.containers,
      endpoints: [
        {
          id: "gw:0.0.0.0:22", address: "0.0.0.0", port: 22, protocol: "tcp", route_kinds: [], no_route_label: "Already open", no_route: "already reachable on every interface: a route would add a second way in, not close this one",
          process: "sshd", label: "SSH", http: false,
          source: "listener" as const, scope: "all" as const, routable: true, suggested_port: 22,
          internet: { state: "open" as const, tool: "ufw", checked_at: new Date(Date.now() - 60_000).toISOString() },
        },
        {
          id: "gw:0.0.0.0:443", address: "0.0.0.0", port: 443, protocol: "tcp", route_kinds: ["http" as const],
          process: "tailscale", label: "HTTPS", http: true, tls: true,
          source: "listener" as const, scope: "all" as const, routable: true,
          container: { id: "e3c4d5e6f7a8", name: "tailscale-exit", image: "tailscale/tailscale:v1.76.1", host_network: true },
          internet: { state: "blocked" as const, tool: "ufw", checked_at: new Date(Date.now() - 60_000).toISOString() },
        },
        {
          id: "gw:127.0.0.1:3001", address: "127.0.0.1", port: 3001, protocol: "tcp", route_kinds: ["http" as const, "tcp" as const],
          process: "docker-proxy", label: "HTTP", http: true,
          source: "listener" as const, scope: "host" as const, routable: true, suggested_port: 3001,
          container: { id: "c1a2b3c4d5e6", name: "monitoring-grafana-1", image: "grafana/grafana:11.2.0", compose_project: "monitoring" },
          routed: [{ kind: "http" as const, id: DEMO_ROUTE_ID, name: "grafana.demo.meshploy.app" }],
        },
        {
          id: "gw:127.0.0.1:9090", address: "127.0.0.1", port: 9090, protocol: "tcp", route_kinds: ["http" as const, "tcp" as const],
          process: "docker-proxy", label: "HTTP", http: true,
          source: "listener" as const, scope: "host" as const, routable: true, suggested_port: 9090,
          container: { id: "d2b3c4d5e6f7", name: "monitoring-prometheus-1", image: "prom/prometheus:v2.54.1", compose_project: "monitoring" },
        },
        {
          id: "gw:0.0.0.0:5433", address: "0.0.0.0", port: 5433, protocol: "tcp", route_kinds: [], no_route_label: "Already open", no_route: "already reachable on every interface: a route would add a second way in, not close this one",
          label: "PostgreSQL", http: false,
          source: "published" as const, scope: "all" as const, routable: true, suggested_port: 5433,
          container: { id: "aa11bb22cc33", name: "legacy-db", image: "postgres:15", compose_project: "legacy" },
          internet: { state: "bypassed" as const, tool: "ufw" },
        },
        {
          id: "gw:0.0.0.0:8096", address: "0.0.0.0", port: 8096, protocol: "tcp", route_kinds: ["http" as const],
          process: "docker-proxy", http: true, label: "HTTP",
          source: "listener" as const, scope: "all" as const, routable: true, suggested_port: 8096,
          via_runtime: true,
          internet: { state: "bypassed" as const, tool: "ufw" },
        },
        {
          id: "gw:127.0.0.1:11434", address: "127.0.0.1", port: 11434, protocol: "tcp", route_kinds: ["http" as const, "tcp" as const],
          process: "ollama", http: false,
          source: "listener" as const, scope: "host" as const, routable: true, suggested_port: 11434,
        },
      ],
    },
  ],
}

// A member's laptop joined as mesh-only, so the mesh access report has a
// person's machine to show. It joined by itself and no admin has looked at it,
// so the overview and the Nodes page show a new machine.
export const demoLaptop = {
  ...demoNodeWorker,
  id: "00000000-0000-0000-0000-000000000013",
  name: "ravi-laptop",
  needs_review: true,
  tailscale_ip: "100.64.0.7",
  k3s_role: "agent",
  mesh_role: "mesh",
  os: "darwin",
  cpu_cores: 0,
  memory_gb: 0,
  disk_gb: 0,
  headscale_id: "3",
  headscale_tags: [],
  headscale_fqdn: "ravi-laptop.meshploy.ts.net",
  k8s_member: false,
  k8s_ready: false,
  k8s_node_name: "",
  active_projects: [],
  owner_id: DEMO_MEMBER_ID as string | undefined,
}

// Ravi's old Mac, already leaving the mesh: removing Ravi has nothing left
// to choose for it.
export const demoLeavingMac = {
  ...demoLaptop,
  id: "00000000-0000-0000-0000-000000000015",
  name: "ravi-old-mac",
  needs_review: false,
  status: "offline",
  tailscale_ip: "100.64.0.9",
  headscale_id: "5",
  headscale_fqdn: "ravi-old-mac.meshploy.ts.net",
  removal_requested_at: demoAt(-HOUR) as string | undefined,
}

// Ravi's phone, added by signing in on it. Away for now, which is an ordinary
// day for a phone: nothing asks for attention.
export const demoPhone = {
  ...demoLaptop,
  id: "00000000-0000-0000-0000-000000000014",
  name: "ravi-phone",
  needs_review: false,
  status: "offline",
  last_seen_at: demoAt(-3 * HOUR),
  headscale_online: false,
  headscale_last_seen: demoAt(-3 * HOUR),
  tailscale_ip: "100.64.0.8",
  os: "phone",
  headscale_id: "4",
  headscale_fqdn: "ravi-phone.meshploy.ts.net",
}
