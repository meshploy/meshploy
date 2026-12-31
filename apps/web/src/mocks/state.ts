import { shopRoutes, shopServices, shopStack, shopVolumes } from "./map-demo"
import * as seed from "./data"

// Demo-only, heterogeneous API records. Never imported by the production API client.
// Values live in memory: reloading deliberately restores the sample workspace.
export type DemoRecord = { id: string; [key: string]: any }
export const now = () => new Date().toISOString()
export const record = (values: Record<string, unknown> = {}): DemoRecord => ({
  id: crypto.randomUUID(),
  created_at: now(),
  updated_at: now(),
  ...values,
})
const projectId = seed.DEMO_PROJECT_ID
export const secondProjectId = "00000000-0000-0000-0000-000000000040"
export const stagingLevelId = "00000000-0000-0000-0000-0000000000b1"
export const stagingWebId = "00000000-0000-0000-0000-0000000000b2"
export const groupId = "00000000-0000-0000-0000-000000000041"
export const modelId = "00000000-0000-0000-0000-0000000000c6"
export const fileId = "00000000-0000-0000-0000-000000000042"
// The managed databases beyond the seeded Postgres, one per engine.
const demoDatabases = (
  [
    ["mysql", "8.4", "mysql:8.4", 3306, 13306, "app", "shop"],
    ["redis", "7", "redis:7", 6379, 16379, "default", "0"],
    ["mongodb", "7", "mongo:7", 27017, 17017, "app", "catalog"],
    ["dragonfly", "1.21", "docker.dragonflydb.io/dragonflydb/dragonfly:v1.21", 6379, 16380, "default", "0"],
    ["clickhouse", "24.8", "clickhouse/clickhouse-server:24.8", 9000, 19001, "default", "events"],
  ] as const
).map(([engine, version, image, port, gatewayPort, dbUser, dbName], i) => {
  const id = `00000000-0000-0000-0000-0000000000d${i}`
  return {
    port,
    gatewayPort,
    nodePort: 31000 + i,
    service: {
      ...seed.demoServiceDb,
      id,
      name: engine,
      image,
      engine,
      version,
      db_user: dbUser,
      db_name: dbName,
      ports: [{ id: `pd${i}`, service_id: id, name: engine, port, is_http: false, is_primary: true, is_public: false, node_port: 31000 + i }],
    },
  }
})

export function firewall(state: string, over: Record<string, unknown> = {}) {
  return { state, tool: "ufw", checked_at: now(), ...over }
}

function tcpRoute(gatewayPort: number, over: Record<string, unknown>) {
  return record({
    organization_id: seed.DEMO_ORG_ID,
    project_id: projectId,
    gateway_port: gatewayPort,
    zone: "public",
    service_id: null,
    service_port: 0,
    node_id: null,
    target_ip: "100.64.0.1",
    target_port: 0,
    allowed_cidrs: [],
    status: "open",
    last_error: "",
    published: true,
    published_changed_at: null,
    published_changed_by: null,
    ...over,
  })
}

export const db: Record<string, DemoRecord[]> = {
  projects: [
    { ...seed.demoProject, env_name: "production", env_level: 0 },
    {
      ...seed.demoProject,
      id: secondProjectId,
      name: "Experiments",
      slug: "experiments",
      env_name: "production",
      env_level: 0,
    },
    // A staging level of the demo project, so the level switcher has
    // something to switch to. Levels start empty: services arrive in one by
    // being promoted into it.
    {
      ...seed.demoProject,
      id: stagingLevelId,
      slug: `${seed.demoProject.slug}-staging`,
      parent_project_id: seed.demoProject.id,
      env_name: "staging",
      env_level: 1,
      sandboxed: true,
    },
  ],
  services: [
    seed.demoServiceApi,
    seed.demoServiceWeb,
    // Backed up, so a level's own copy of it can be cloned in the demo.
    { ...seed.demoServiceDb, has_backup: true },
    ...demoDatabases.map((d) => d.service),
    ...shopServices,
    // web, built in staging from a newer commit than production runs, so the
    // board has a promotion waiting.
    {
      ...seed.demoServiceWeb,
      id: stagingWebId,
      project_id: stagingLevelId,
      lineage_id: seed.demoServiceWeb.id,
      image: "ghcr.io/demo/web:sha-4a1b9c2",
      deployed_at: new Date(Date.now() - 40 * 60_000).toISOString(),
    },
  ],
  // The app group: web, built in staging and promoted to production.
  "promotion-groups": [
    {
      id: "00000000-0000-0000-0000-000000000051",
      project_id: seed.demoProject.id,
      name: "app",
      path: [stagingLevelId, seed.demoProject.id],
      lineages: [seed.demoServiceWeb.id],
    },
  ],
  jobs: [seed.demoJob],
  volumes: [{ ...seed.demoVolume, stack_id: null }, ...shopVolumes],
  stacks: [
    seed.demoStack,
    shopStack,
    // A stack whose file lives in git, as a migrated monorepo's does: carried
    // across with its file and not synced here yet.
    {
      ...seed.demoStack,
      id: "00000000-0000-0000-0000-0000000000c2",
      name: "monorepo",
      git_mode: "repo" as const,
      git_repo: "acme/power-insight",
      git_branch: "main",
      git_path: "./docker-compose.yml",
      spec: "services:\n  ui:\n    build: ./ui\n",
    },
  ],
  routes: [
    ...shopRoutes,
    // web's address in production and its derived one in staging, so the
    // board's cards have something to open.
    ...[
      { id: "00000000-0000-0000-0000-0000000000f1", host: "app", project: seed.demoProject.id, service: seed.demoServiceWeb.id },
      { id: "00000000-0000-0000-0000-0000000000f2", host: "app-staging", project: stagingLevelId, service: stagingWebId },
    ].map((r) => ({
      ...seed.demoRoute,
      id: r.id,
      project_id: r.project,
      subdomain: r.host,
      hostname: `${r.host}.demo.example.com`,
      domain_id: "00000000-0000-0000-0000-0000000000d1",
      stack_id: null,
      custom_domain_verified: false,
      targets: [{ id: `${r.id.slice(0, -2)}a${r.id.slice(-1)}`, route_id: r.id, service_id: r.service, target_port: 3000, weight: 100,
        path: "/", strip_path: false, node_id: null, target_ip: "100.64.0.2", redirect_route_id: null, redirect_code: 301 }],
    })),
    {
      ...seed.demoRoute,
      stack_id: null,
      custom_domain_verified: true,
      targets: seed.demoRoute.targets.map((t) => ({
        ...t,
        path: "/",
        strip_path: false,
        node_id: null,
        target_ip: "100.64.0.2",
        redirect_route_id: null,
        redirect_code: 301,
      })),
    },
    // Routes on the base domains, so a domain's page has something to list and
    // the on-demand one cannot be removed while a route holds it.
    ...[
      { host: "shop", domain: "00000000-0000-0000-0000-0000000000d1", zone: "public", published: true },
      { host: "grafana", domain: "00000000-0000-0000-0000-0000000000d1", zone: "internal", published: true },
      { host: "blog", domain: "00000000-0000-0000-0000-0000000000d2", zone: "public", published: false },
    ].map((r, i) => ({
      ...seed.demoRoute,
      id: `00000000-0000-0000-0000-0000000000e${i + 1}`,
      subdomain: r.host,
      zone: r.zone,
      domain_id: r.domain,
      published: r.published,
      hostname:
        r.domain.endsWith("d1")
          ? `${r.host}.${r.zone === "internal" ? "internal." : ""}demo.example.com`
          : `${r.host}.apps.example.org`,
      stack_id: null,
      custom_domain_verified: false,
      targets: [],
    })),
    {
      ...seed.demoRoute,
      id: "00000000-0000-0000-0000-0000000000e9",
      subdomain: "",
      hostname: "store.customer.example",
      domain_id: null,
      stack_id: null,
      custom_domain_verified: false,
      custom_domain_verify_token: "7d2e9a0c4b1f8e3a6c5d0b9f2e7a4c1d",
      targets: [],
    },
  ],
  // The demo database, published on the gateway, so a TCP route has a page.
  // One published port per managed database engine, so each engine's connect
  // command can be seen, and one to a plain port on a node, which has none.
  "tcp-routes": [
    // Each firewall verdict the host agent can give, spread across the routes.
    tcpRoute(15432, { service_id: seed.DEMO_SVC_DB, service_port: 5432, target_port: 31432, host_firewall: firewall("blocked") }),
    ...demoDatabases.map((d) =>
      tcpRoute(d.gatewayPort, {
        service_id: d.service.id,
        service_port: d.port,
        target_port: d.nodePort,
        host_firewall:
          d.service.engine === "mysql" ? firewall("restricted", { sources: ["203.0.113.0/24", "10.0.0.0/8"] })
          : d.service.engine === "mongodb" ? { state: "unknown", reason: "the host agent's last report is out of date" }
          : firewall("open"),
      })
    ),
    tcpRoute(19000, {
      node_id: seed.DEMO_NODE_W1,
      target_ip: "100.64.0.2",
      target_port: 9000,
      allowed_cidrs: ["203.0.113.0/24", "10.0.0.0/8"],
      host_firewall: firewall("blocked"),
    }),
    // A container running outside Meshploy on the gateway, published to the
    // mesh: the case an address target and a zone exist for.
    tcpRoute(3580, {
      zone: "mesh",
      target_ip: "127.0.0.1",
      target_port: 3580,
      host_firewall: {
        state: "open",
        reason: "this port is bound to the mesh address, so the host firewall does not apply to it",
      },
    }),
  ],
  "variable-groups": [
    // Postgres's connection, published for the services that read it: api
    // does, so deleting Postgres has someone to warn about.
    record({
      id: "00000000-0000-0000-0000-0000000000b5",
      project_id: projectId,
      service_id: seed.DEMO_SVC_DB,
      name: "postgres",
      description: "Connection details for postgres",
      system_managed: true,
      items: [],
    }),
    record({
      id: groupId,
      project_id: projectId,
      name: "Production environment",
      description: "Shared application configuration",
      system_managed: false,
      items: [
        record({
          group_id: groupId,
          key: "NODE_ENV",
          value: "production",
          is_secret: false,
        }),
        record({ group_id: groupId, key: "API_KEY", is_secret: true }),
      ],
    }),
  ],
  "config-files": [
    record({
      id: fileId,
      project_id: projectId,
      name: "application-config",
      path: "/etc/app/config.json",
      stack_id: null,
      size: 64,
      services: [],
      attached_services: [],
    }),
  ],
  models: [
    record({
      id: modelId, project_id: projectId, name: "auraface", source: "huggingface", repo: "fal/AuraFace-v1",
      revision: "af6d057c9b0ec4071d4c49c80e3539258798b609", license: "apache-2.0", storage_gb: 1, stack_id: null,
      files: [{ path: "glintr100.onnx", size_bytes: 260694151, sha256: "a7933ea5330113b01c9b60351d8f4c33003f145d8470ac5f0e52ee2effe25c60", checked_against: "publisher" }],
      services: [],
      copies: [{ id: "00000000-0000-0000-0000-0000000000c7", node_id: seed.demoNodeWorker.id, node_name: seed.demoNodeWorker.name, level_id: projectId, level_name: "", status: "ready", outdated: false, bytes_done: 260694151, bytes_total: 260694151, message: "", last_used_at: seed.DEMO_NOW }],
    }),
  ],
  nodes: [seed.demoNodeGateway, seed.demoNodeWorker, seed.demoLaptop, seed.demoPhone, seed.demoLeavingMac].map((n) => ({
    ...n,
    // What runs where: the worker carries staging and the Experiments
    // project too, so the workspace map has each level on a machine.
    active_projects: n.id === seed.demoNodeWorker.id ? [...n.active_projects, stagingLevelId, secondProjectId] : n.active_projects,
    // Both cluster nodes are prepared for sandboxed projects, so the
    // sandboxed staging level can run where its services are pinned.
    k3s_labels: n.mesh_role === "mesh" ? {} : { ...((n as { k3s_labels?: Record<string, string> }).k3s_labels ?? {}), "meshploy.com/sandbox": "true" },
    public_ip: "203.0.113.10",
    created_at: seed.DEMO_NOW,
    updated_at: seed.DEMO_NOW,
  })),
  members: [
    seed.demoOrgMember,
    seed.demoOrgMemberRavi,
    record({
      user_id: "00000000-0000-0000-0000-000000000043",
      user_name: "Alex Morgan",
      user_email: "alex@example.com",
      totp_enabled: false,
      role: "member",
    }),
  ],
  agents: [
    record({
      id: "00000000-0000-0000-0000-000000000044",
      name: "Deployment assistant",
      role: "member",
      tokens: [
        record({
          name: "CI pipeline",
          token_prefix: "mpa_demo",
          last_used_at: now(),
          created_by: seed.DEMO_MEMBER_ID,
        }),
      ],
    }),
  ],
  invitations: [],
  "git-integrations": [
    record({
      id: seed.DEMO_GIT_GITHUB_ID,
      name: "Team GitHub",
      provider: "github",
      auth_method: "app",
      base_url: "https://github.com",
      connected: true,
      organization_id: seed.DEMO_ORG_ID,
    }),
    record({
      id: seed.DEMO_GIT_GITLAB_ID,
      name: "Demo GitLab",
      provider: "gitlab",
      auth_method: "pat",
      base_url: "https://gitlab.com",
      connected: true,
      organization_id: seed.DEMO_ORG_ID,
    }),
    record({
      id: seed.DEMO_GIT_BITBUCKET_ID,
      name: "Demo Bitbucket",
      provider: "bitbucket",
      auth_method: "pat",
      base_url: "",
      groups: "demo-workspace",
      connected: true,
      organization_id: seed.DEMO_ORG_ID,
    }),
  ],
  "registry-integrations": [
    record({
      name: "Meshploy registry",
      provider: "builtin",
      endpoint: "registry.mesh.internal:5000",
      namespace: "demo",
      organization_id: seed.DEMO_ORG_ID,
    }),
  ],
  "storage-integrations": [
    record({
      id: "00000000-0000-0000-0000-0000000000c1",
      name: "Demo backups",
      provider: "s3",
      endpoint: "",
      region: "eu-west-1",
      bucket: "meshploy-demo",
      organization_id: seed.DEMO_ORG_ID,
    }),
  ],
  "notification-channels": [
    record({
      organization_id: seed.DEMO_ORG_ID,
      name: "Ops alerts",
      type: "email",
      config: { address: "ops@demo.meshploy.app" },
      events: ["deploy.failed", "node.offline"],
      enabled: true,
    }),
  ],
  // Three base domains, so every state the Domains page has can be seen
  // offline: the primary on NS delegation, a second served on-demand, and one
  // just added that is waiting for its TXT record.
  domains: [
    record({
      id: "00000000-0000-0000-0000-0000000000d1",
      organization_id: seed.DEMO_ORG_ID,
      base_domain: "demo.example.com",
      internal_subdomain: "internal",
      preview_subdomain: "preview",
      verified: true,
      is_primary: true,
      dns_mode: "delegation",
    }),
    record({
      id: "00000000-0000-0000-0000-0000000000d2",
      organization_id: seed.DEMO_ORG_ID,
      base_domain: "apps.example.org",
      internal_subdomain: "internal",
      preview_subdomain: "preview",
      verified: true,
      is_primary: false,
      dns_mode: "ondemand",
      verify_token: "3f9c2a7e1b8d4c6f0a5e9b2d7c1f8a4e",
    }),
    record({
      id: "00000000-0000-0000-0000-0000000000d3",
      organization_id: seed.DEMO_ORG_ID,
      base_domain: "shop.example.net",
      internal_subdomain: "internal",
      preview_subdomain: "preview",
      verified: false,
      is_primary: false,
      dns_mode: "delegation",
      verify_token: "a41e0c9d7b3f2e8a6c5d1b0f9e7a3c2d",
    }),
  ],
  deployments: [
    ...demoDeployHistory(),
    seed.demoDeployment,
    // web in staging was built from develop; production runs an older commit
    // of it, promoted up from staging.
    {
      ...seed.demoDeployment,
      id: "00000000-0000-0000-0000-0000000000b3",
      service_id: stagingWebId,
      image: "ghcr.io/demo/web:sha-4a1b9c2",
      build_job_name: "build-web-4a1b9c2",
      source: "build",
      source_branch: "develop",
      source_commit: "4a1b9c2",
      source_commit_message: "Add the dark checkout page",
      deployed_at: new Date(Date.now() - 40 * 60_000).toISOString(),
      created_at: new Date(Date.now() - 42 * 60_000).toISOString(),
    },
    {
      ...seed.demoDeployment,
      id: "00000000-0000-0000-0000-0000000000b4",
      service_id: seed.demoServiceWeb.id,
      image: seed.demoServiceWeb.image,
      build_job_name: "",
      source: "promotion",
      from_level: "staging",
      source_branch: "develop",
      source_commit: "9e3f210",
      source_commit_message: "Cache product images",
    },
  ],
  runs: [seed.demoJobRun, ...demoRunHistory()],
  // Every demo database is backed up nightly, as a real workspace should be.
  // Postgres has a good backup to clone from; the rest are set up but have not
  // run yet, which is what the board's "no backup yet" says for them.
  backups: [seed.demoServiceDb, ...demoDatabases.map((d) => d.service)].map((svc, i) =>
    record({
      id: `00000000-0000-0000-0000-000000000${300 + i}`,
      service_id: svc.id,
      storage_integration_id: "00000000-0000-0000-0000-0000000000c1",
      schedule: "0 2 * * *",
      retention_days: 14,
      enabled: true,
      last_backup_at: svc.id === seed.demoServiceDb.id ? new Date(Date.now() - 6 * 3_600_000).toISOString() : null,
      last_backup_status: svc.id === seed.demoServiceDb.id ? "success" : null,
    })
  ),
  // The demo database's backups, proved each night by restoring them into a
  // scratch copy; one failed early in the week, when its storage was full.
  restoreChecks: [0, 1, 2, 3, 4].map((day) => {
    const at = Date.now() - (6 + 24 * day) * 3_600_000
    const failed = day === 3
    return record({
      id: `00000000-0000-0000-0000-000000000${400 + day}`,
      backup_config_id: "00000000-0000-0000-0000-000000000300",
      service_id: seed.demoServiceDb.id,
      key: `backups/demo-db/${new Date(at).toISOString().slice(0, 10)}.sql.gz`,
      backup_at: new Date(at - 20 * 60_000).toISOString(),
      bytes: 24_832_000 - day * 180_000,
      manual: false,
      status: failed ? "failed" : "passed",
      started_at: new Date(at).toISOString(),
      finished_at: new Date(at + 52_000).toISOString(),
      restore_seconds: failed ? 0 : 38 - day,
      tables: failed ? null : 14,
      rows: failed ? null : 182_406 - day * 812,
      error: failed ? "the restore failed: gzip: stdin: unexpected end of file" : "",
    })
  }),
  permissions: [
    record({ user_id: seed.DEMO_MEMBER_ID, resource_type: "service", resource_id: seed.DEMO_SVC_DB, action: "view" }),
    // The deployment assistant sees the project, deploys its api alone and
    // sees staging: its page shows a project, a service in it and a level.
    record({ user_id: "00000000-0000-0000-0000-000000000044", resource_type: "project", resource_id: seed.DEMO_PROJECT_ID, action: "view" }),
    record({ user_id: "00000000-0000-0000-0000-000000000044", resource_type: "service", resource_id: seed.DEMO_SVC_API, action: "deploy" }),
    record({ user_id: "00000000-0000-0000-0000-000000000044", resource_type: "project", resource_id: stagingLevelId, action: "view" }),
  ],
}
export const org = { ...seed.demoOrg }
export const user = { ...seed.demoUser }
export const settings: Record<string, any> = {}
export const buildConfigs: Record<string, any> = {
  // A CI job deploys this one through its webhook, last via the install's API
  // name - so moving the primary and retiring the old domain has one to show.
  [seed.DEMO_SVC_API]: {
    ...seed.demoBuildConfig,
    deploy_hook_host: "api.demo.example.com",
    deploy_hook_called_at: seed.demoAt(-2 * 3_600_000),
  },
  // A second one on Bitbucket, so the auto-deploy screens can be seen on more
  // than one provider without connecting anything.
  [seed.DEMO_SVC_WEB]: {
    ...seed.demoBuildConfig,
    id: "00000000-0000-0000-0000-000000000021",
    service_id: seed.DEMO_SVC_WEB,
    git_integration_id: seed.DEMO_GIT_BITBUCKET_ID,
    git_repo: "demo-workspace/web",
    branch: "main",
    builder: "dockerfile",
  },
  // Its copy in staging builds develop, where the group enters.
  [stagingWebId]: {
    ...seed.demoBuildConfig,
    id: "00000000-0000-0000-0000-000000000022",
    service_id: stagingWebId,
    git_integration_id: seed.DEMO_GIT_BITBUCKET_ID,
    git_repo: "demo-workspace/web",
    branch: "develop",
    builder: "dockerfile",
  },
}
export const attachments: Record<string, string[]> = {
  [seed.DEMO_SVC_API]: [groupId, "00000000-0000-0000-0000-0000000000b5"],
}
export function projectCounts(p: DemoRecord) {
  const count = (kind: string, filter = (_r: DemoRecord) => true) =>
    db[kind].filter((r) => r.project_id === p.id && filter(r)).length
  return {
    ...p,
    services_count: count("services", (r) => r.type !== "database"),
    databases_count: count("services", (r) => r.type === "database"),
    routes_count: count("routes") + count("tcp-routes"),
    variables_count: count("variable-groups"),
    jobs_count: count("jobs"),
    stacks_count: count("stacks"),
    volumes_count: count("volumes"),
    config_files_count: count("config-files"),
    models_count: count("models"),
    stats: projectStats(p),
    levels: db.projects
      .filter((l) => l.parent_project_id === p.id && !l.preview_of)
      .sort((a, b) => a.env_level - b.env_level)
      .map((l) => ({ project_id: l.id, name: l.env_name, level: l.env_level })),
  }
}
/** The overview cards' breakdowns, as the API computes them. */
export function projectStats(p: DemoRecord) {
  const out: Record<string, Record<string, number>> = {}
  const add = (kind: string, key: string) => {
    out[kind] ??= {}
    out[kind][key] = (out[kind][key] ?? 0) + 1
  }
  const mine = (kind: string) => (db[kind] ?? []).filter((r) => r.project_id === p.id)
  for (const s of mine("services")) add(s.type === "database" ? "databases" : "services", s.status ?? "stopped")
  for (const s of mine("stacks")) add("stacks", s.status ?? "idle")
  for (const v of mine("volumes")) add("volumes", v.status ?? "idle")
  for (const r of mine("routes")) add("routes", r.published === false ? "paused" : r.zone === "internal" ? "internal" : "https")
  for (const _ of mine("tcp-routes")) add("routes", "tcp")
  for (const j of mine("jobs")) {
    add("jobs", j.schedule ? "scheduled" : "manual")
    if (j.status === "failed") add("jobs", "failed")
  }
  for (const g of mine("variable-groups")) add("variables", g.service_id ? "published" : "shared")
  for (const f of mine("config-files")) add("config_files", f.attached_services?.length ? "attached" : "unused")
  for (const m of mine("models")) add("models", (m.services ?? []).length ? "attached" : "unused")
  return out
}

/**
 * Two weeks of the demo's shipping, so the overview's delivery chart and
 * numbers have something to show: api built and deployed from main, with one
 * failed deploy fixed two hours later; web built in staging from develop and
 * promoted to production. Each service's newest one here is what its card
 * shows, so they match the rest of the demo.
 */
function demoDeployHistory() {
  const ago = (days: number, hours = 0) => new Date(Date.now() - days * 86_400_000 + hours * 3_600_000).toISOString()
  const id = (n: number) => `00000000-0000-0000-0000-000000000${String(100 + n).padStart(3, "0")}`
  const dep = (n: number, service: string, at: string, status: string, fields: Record<string, unknown>) => ({
    ...seed.demoDeployment, id: id(n), service_id: service, status, created_at: at, updated_at: at,
    deployed_at: status === "success" ? at : null, build_job_name: "", log: "[demo] history", ...fields,
  })
  const api = (n: number, days: number, hours: number, status: string, commit: string, message: string) =>
    dep(n, seed.DEMO_SVC_API, ago(days, hours), status, { image: `ghcr.io/demo/api:${commit}`, source: "build", source_branch: "main", source_commit: commit, source_commit_message: message })
  const staging = (n: number, days: number, commit: string, message: string) =>
    dep(n, stagingWebId, ago(days), "success", { image: `ghcr.io/demo/web:sha-${commit}`, source: "build", source_branch: "develop", source_commit: commit, source_commit_message: message })
  const promoted = (n: number, days: number, builtDays: number, commit: string, message: string) =>
    dep(n, seed.demoServiceWeb.id, ago(days), "success", {
      image: `ghcr.io/demo/web:sha-${commit}`, source: "promotion", from_level: "staging", arrival: "promotion",
      source_branch: "develop", source_commit: commit, source_commit_message: message, image_built_at: ago(builtDays),
    })
  return [
    // The oldest image was removed to keep api to its last three.
    { ...api(1, 13, 0, "success", "5d1e0a7", "Add request logging"), image_removed_at: ago(8) },
    api(2, 11, 0, "failed", "8c24f19", "Upgrade the router"),
    api(3, 11, 2, "success", "b7e3d40", "Fix the router upgrade"),
    api(4, 8, 0, "success", "e91a6c3", "Cache sessions"),
    api(5, 4, 0, "success", "31f0b2d", "Tune the connection pool"),
    staging(6, 12, "0a4c7e1", "Add product search"),
    staging(7, 9, "6b2f913", "Speed up the product grid"),
    staging(8, 6, "d83a5f0", "Show stock on product pages"),
    staging(9, 3, "9e3f210", "Cache product images"),
    promoted(10, 11, 12, "0a4c7e1", "Add product search"),
    promoted(11, 7, 9, "6b2f913", "Speed up the product grid"),
    promoted(12, 2, 3, "9e3f210", "Cache product images"),
  ]
}

/** The demo's migration job, run most days, failing once. */
function demoRunHistory() {
  return [1, 2, 4, 5, 6, 8, 9, 10, 12, 13].map((days, i) => {
    const at = new Date(Date.now() - days * 86_400_000).toISOString()
    return {
      ...seed.demoJobRun, id: `00000000-0000-0000-0000-000000000${200 + i}`,
      status: days === 6 ? "failed" : "success", created_at: at, started_at: at, finished_at: at,
    }
  })
}

// Open pull requests of the demo project's repository, one per state a
// preview can be in. Those that run have a level, its services and a route.
export const stagingRootId = seed.demoProject.id
export function demoPreviews(): DemoRecord[] {
  const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
  const pull = (number: number, title: string, branch: string, commit: string, minutes: number, over: Record<string, unknown>) =>
    ({ id: crypto.randomUUID(), project_id: stagingRootId, repo: "acme/shop", number, title, branch, commit, deployed_commit: commit,
      url: `https://github.com/acme/shop/pull/${number}`, last_activity_at: ago(minutes), created_at: ago(minutes + 60), updated_at: ago(minutes), ...over })
  const level = (number: number, statuses: Record<string, string>) => {
    const id = crypto.randomUUID()
    db.projects.push({ ...seed.demoProject, id, slug: `${seed.demoProject.slug}-pr-${number}`, parent_project_id: stagingRootId,
      preview_of: stagingLevelId, env_name: `pr-${number}`, env_level: 1000 })
    for (const [name, status] of Object.entries(statuses)) {
      const src = name === "web" ? seed.demoServiceWeb : name === "api" ? seed.demoServiceApi : seed.demoServiceDb
      db.services.push({ ...src, id: crypto.randomUUID(), project_id: id, name, status })
    }
    db.routes.push({ ...db.routes[0], id: crypto.randomUUID(), project_id: id, hostname: `shop-pr-${number}.example.com`, published: true, targets: [] })
    return { level_id: id, status: "live" }
  }
  return [
    pull(131, "Show delivery dates at checkout", "delivery-dates", "9f31c0a77be2", 2, level(131, { web: "deploying", api: "running", postgres: "running" })),
    pull(128, "New product page", "product-page", "4be07d2f91aa", 38, level(128, { web: "running", api: "running", postgres: "running" })),
    pull(126, "Move the cart to the new API", "cart-api", "c2205be8d013", 95, { ...level(126, { web: "running", api: "stopped", postgres: "running" }),
      error: "api: a preview does not use production's database: api has the address of postgres in production typed into its variables" }),
    pull(124, "Upgrade to Node 24", "node-24", "77aa91c4e0f5", 180, level(124, { web: "failed", api: "running", postgres: "running" })),
    pull(122, "Tidy up the footer links", "footer-links", "e81b3390cd4e", 260, { status: "waiting", deployed_commit: "" }),
    pull(109, "Try a darker header", "darker-header", "0d5f6ab2c918", 9 * 24 * 60, { status: "idle" }),
  ]
}
db["preview-settings"] = [{ id: crypto.randomUUID(), project_id: stagingRootId, base_level_id: stagingLevelId, max_active: 5, idle_days: 7, use_production_database: false, comments_off: false, checked_at: new Date(Date.now() - 70_000).toISOString() }]
db.previews = []
db.previews.push(...demoPreviews())
