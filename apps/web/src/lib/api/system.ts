import { apiFetch } from "./core"

export interface VersionInfo {
  current: string
  /** "stable" (cut from a release tag), "edge" (built from main), or "dev". */
  channel: string
  latest: string
  update_available: boolean
  release_url: string
  /** When GitHub was last asked. */
  checked_at?: string
}

export interface ExposedPort {
  port: number
  service: string
  /** Why this port matters, where the service name alone does not say. */
  note?: string
}

export interface Exposure {
  /** What install.sh saw on the host: none, ufw, firewalld, or unknown. */
  firewall_state: string
  /** When the installer looked (RFC3339). Absent on older installs. */
  checked_at?: string
  /** Populated only when firewall_state is "none". */
  ports: ExposedPort[]
  dismissed: boolean
  /** How this gateway gets certificates: "delegation" when it runs its own
   *  authoritative DNS and holds a wildcard, "ondemand" when DNS stays with
   *  the operator's provider. An internal route differs between the two. */
  dns_mode?: "delegation" | "ondemand" | "local"
}

/** A stage of the migration, in the order they run. */
export type MigrationStage =
  | "detect" | "plan" | "credential" | "prepare" | "move" | "cutover" | "rollback" | "finish"

/** One group of the plan and where it has got to. */
export interface GroupProgress {
  id: string
  name: string
  members?: string[]
  moved: boolean
  moved_at?: string
  /** Why the last attempt stopped. The group put itself back, so this is a
   *  reason to read rather than damage to repair. */
  error?: string
  can_move: boolean
  blockers?: string[]
  /** The hostnames this group serves. A group that cannot move loses them when
   *  the ports change hands. */
  domains?: string[]
  data?: string[]
  downtime?: string
}

/** Where the migration has got to, summarised on the host from its journal. */
export interface MigrationStatus {
  updated_at: string
  prepared: boolean
  cut_over: boolean
  finished: boolean
  /** The ports were taken before every group moved; the old edge serves the rest from a side port. */
  edge_first?: boolean
  groups: GroupProgress[]
}

/** A request the console queued for the host agent. */
export interface HostRequestState {
  id: string
  state: "queued" | "running" | "succeeded" | "failed"
  requested_at: string
  finished_at?: string
  error?: string
}

export interface MigrationState {
  agent_reporting: boolean
  detect: unknown | null
  detect_at?: string
  plan: unknown | null
  plan_at?: string
  prepare: unknown | null
  prepare_at?: string
  move: unknown | null
  move_at?: string
  cutover: unknown | null
  cutover_at?: string
  rollback: unknown | null
  rollback_at?: string
  finish: unknown | null
  finish_at?: string
  status: MigrationStatus | null
  status_at?: string
  requests: Record<string, HostRequestState>
}

/** Whether the gateway's host agent is reporting. */
export interface HostAgentStatus {
  reporting: boolean
  version?: string
  started_at?: string
  heartbeat_at?: string
  tasks?: Record<string, { ok: boolean; error?: string; at: string }>
  /** ufw, firewalld, iptables or none. */
  firewall?: string
}

/**
 * The gateway's edge name: edge.<primary domain>. A custom hostname pointed at
 * it with a CNAME follows the gateway to another machine; an A record to
 * `public_ip` pins it to this one. `resolves` is false until the name answers
 * with that address in public DNS, and the console then asks for the A record.
 */
export interface GatewayEdge {
  name: string
  public_ip: string
  resolves: boolean
  /** A local install's own certificate authority, "sha256:<hex>": what a device shows before trusting it. */
  local_ca_fingerprint?: string
}

/** Stable slug for the host-exposure advisory. */
export const NOTICE_HOST_EXPOSURE = "host-exposure"

/** The overview's "start here" panel. It hides itself once a service has a
 *  route, so dismissing it is only for someone who would rather not read it. */
export const NOTICE_GETTING_STARTED = "getting-started"

/** The overview's "the gateway still runs builds" row, for someone who keeps
 *  builds there on purpose. */
export const NOTICE_GATEWAY_BUILDS = "gateway-builds"

/**
 * Upgrading the server from the console. The API only queues a request; a
 * systemd unit on the gateway runs the upgrade and reports progress back.
 */
export interface UpgradeStatus {
  /** The updater is on (`sudo meshploy updater start`) and the host agent is reporting. */
  enabled: boolean
  /** The updater is on, but the host agent that runs upgrades is not reporting. */
  agent_stopped?: boolean
  /** The current user owns this server, the only one who upgrades it. */
  owner?: boolean
  /** The current user may start an upgrade: the server's owner, while enabled. */
  can_upgrade: boolean
  /** A request is queued and the server has not picked it up yet. */
  pending: boolean
  pending_id?: string
  /** The current or last run. Empty when there has never been one. */
  id: string
  /** running, succeeded, failed, interrupted, or empty. */
  state: string
  step: string
  channel: string
  cli_from: string
  cli_to: string
  started_at: string
  finished_at: string
  error: string
  /** "enterprise" when the run switches to the Enterprise images. */
  edition?: string
  /** The end of the run's log. Only the server's owner receives it. */
  log_tail: string[]
}

/** The cluster's k3s, and its upgrades. */
export interface K3sStatus {
  /** The current user owns this server, the only one who upgrades it. */
  owner: boolean
  /** The gateway's host agent reports. */
  enabled: boolean
  /** An upgrade is asked for and the host agent has not taken it yet. */
  pending: boolean
  /** The request asked about, once the host agent took it. */
  request?: { state: string; error?: string; finished_at?: string }
  /** Absent until the gateway has reported. Members get the releases alone. */
  report?: {
    checked_at: string
    current: string
    settings: K3sSettings
    /** The validated release an upgrade moves to. */
    next?: string
    /** The Meshploy `next` asks for, when this one is older. */
    needs_meshploy?: string
    /** The oldest validated release, when `current` is too old to move to any. */
    too_old_for?: string
    machines?: K3sMachine[]
    updater_off?: boolean
    /** Machines to restart for the last upgrade to be complete. */
    reboot?: string[]
    /** Machines that missed it, being off. */
    behind?: string[]
    /** What kept the patch from starting the last night. */
    night_blocked?: string
    error?: string
  }
  /** The last upgrade. */
  run?: {
    id: string
    state: string
    step: string
    from: string
    to: string
    finished_at: string
    error: string
    /** The machine the error is about. */
    failed_on?: string
    rolled_back: boolean
    server_moved: boolean
    /** Going back restores the cluster's database: changes are refused until then. */
    stranded?: boolean
    moved?: string[]
    /** The one machine being brought to the release, unnamed for members. Once the run is over, one that could not go back. */
    catch_up?: { machine: string }
    log?: string[]
  }
  /** The last upgrade is running now. */
  live: boolean
}

export interface K3sSettings {
  auto: boolean
  /** From 0 to 23, on the server's clock. */
  hour: number
}

export interface K3sMachine {
  name: string
  server: boolean
  version: string
  online: boolean
}

export type ReleaseChannel = "stable" | "edge"

export interface ChannelCommit {
  /** Short commit. */
  sha: string
  /** First line of the commit message. Absent when only the commit is known. */
  subject: string
  date: string
}

/**
 * Both release channels, where this server is on them, and whether it may move
 * to the other one. Built from GitHub; `unavailable` says what is missing when
 * it could not be reached.
 */
export interface Channels {
  current: {
    version: string
    /** stable, edge, or empty for a development build. */
    channel: string
    /** The commit an edge build was cut from. */
    commit: string
  }
  stable: { releases: { tag: string; published_at: string; url: string }[] }
  edge: {
    /** The newest commit an edge server can pull. */
    head?: ChannelCommit
    /** Commits on main since the latest release. */
    ahead_by: number
    /** Those commits, newest first, at most 30. */
    commits: ChannelCommit[]
  }
  /** Absent on a development build. */
  switch?: {
    to: ReleaseChannel
    /** Only forward: edge to stable waits until a release includes the build. */
    allowed: boolean
    reason?: string
    /** What the switch brings, newest first, at most 30 of `total`. */
    changes: ChannelCommit[]
    total: number
  }
  unavailable?: string
}

/** This server's link to Meshploy Cloud. Read and changed by its owner only. */
export interface FleetLink {
  linked: boolean
  /** Who the server is linked to, as Meshploy Cloud named them. */
  account?: string
  connect_url?: string
  /** The owner's switch: on, the server reports its state; off, nothing is sent. */
  report: boolean
  connected: boolean
  connected_at?: string
  last_error?: string
  linked_at?: string
  /** The owner's switch: agent apps may act, through Meshploy Cloud, as people here who linked their accounts. */
  agent_apps: boolean
  /** How many people here linked their Meshploy accounts. */
  people: number
  /** Meshploy Cloud runs this server: its people reach it through their accounts without linking them. */
  managed?: boolean
}

/** A person's own Meshploy account on this server. */
export interface MyMeshployAccount {
  server_linked: boolean
  /** The server's owner allows agent apps. */
  available: boolean
  linked: boolean
  email?: string
  linked_at?: string
  app_url?: string
  /** People here reach it through their Meshploy accounts without linking them. */
  managed?: boolean
}

/** One call an agent app made here, acting as you. */
export interface AgentCall {
  id: string
  at: string
  app: string
  method: string
  path: string
  status: number
  refused?: string
}

export const system = {
  /** The server's public addresses, for someone not signed in. */
  loginInfo: () => apiFetch<{ api_url: string; headscale_url: string }>("/api/v1/system/login-info"),

  versionInfo: (token: string) =>
    apiFetch<VersionInfo>("/api/v1/system/version", {}, token),

  /** Ask GitHub now, past the API's caches. At most one real check every 30 seconds. */
  checkForUpdates: (token: string) =>
    apiFetch<VersionInfo>("/api/v1/system/check-updates", { method: "POST" }, token),

  exposure: (token: string) =>
    apiFetch<Exposure>("/api/v1/system/exposure", {}, token),

  /** The name a custom hostname points at, and whether it resolves here yet. */
  edge: (token: string) => apiFetch<GatewayEdge>("/api/v1/system/edge", {}, token),

  /** Every advisory the current user has dismissed. One call for all of them. */
  dismissedNotices: (token: string) =>
    apiFetch<{ dismissed: string[] }>("/api/v1/system/notices", {}, token),

  dismissNotice: (key: string, token: string) =>
    apiFetch<void>(`/api/v1/system/notices/${key}/dismiss`, { method: "POST" }, token),

  upgradeStatus: (token: string) =>
    apiFetch<UpgradeStatus>("/api/v1/system/upgrade", {}, token),

  /**
   * Upgrade on the server's own channel and edition, or switch channel, or
   * switch to the Enterprise images the active licence grants. The image comes
   * from the licence on the server, never from here.
   */
  requestUpgrade: (token: string, opts?: { channel?: ReleaseChannel; edition?: "enterprise" }) =>
    apiFetch<UpgradeStatus>(
      "/api/v1/system/upgrade",
      opts && (opts.channel || opts.edition)
        ? { method: "POST", body: JSON.stringify(opts) }
        : { method: "POST" },
      token
    ),

  /** With the request an upgrade or a settings change returned, how it went. */
  k3s: (token: string, request?: string) =>
    apiFetch<K3sStatus>(`/api/v1/system/k3s${request ? `?request=${request}` : ""}`, {}, token),

  /** To the release shown: refused when the server would move to another by now. */
  upgradeK3s: (release: string, token: string) =>
    apiFetch<{ request: string }>("/api/v1/system/k3s/upgrade", { method: "POST", body: JSON.stringify({ release }) }, token),

  setK3sSettings: (settings: K3sSettings, token: string) =>
    apiFetch<{ request: string }>("/api/v1/system/k3s/settings", { method: "PUT", body: JSON.stringify(settings) }, token),

  hostAgent: (token: string) =>
    apiFetch<HostAgentStatus>("/api/v1/system/host-agent", {}, token),

  /** Where migrating this server off another platform has got to. */
  migration: (token: string) =>
    apiFetch<MigrationState>("/api/v1/system/migrate/dokploy", {}, token),

  /**
   * Ask the host agent to run a stage. It is queued, not run here: the API has
   * no access to the host, and the agent on the gateway does the work.
   */
  requestMigration: (token: string, kind: MigrationStage, body?: { group?: string; volumes?: boolean; edge_first?: boolean }) =>
    apiFetch<HostRequestState>(
      `/api/v1/system/migrate/dokploy/${kind}`,
      { method: "POST", body: JSON.stringify(body ?? {}) },
      token
    ),

  channels: (token: string) =>
    apiFetch<Channels>("/api/v1/system/channels", {}, token),

  fleet: (token: string) => apiFetch<FleetLink>("/api/v1/system/fleet", {}, token),

  linkFleet: (linkToken: string, token: string) =>
    apiFetch<FleetLink>("/api/v1/system/fleet", { method: "POST", body: JSON.stringify({ token: linkToken }) }, token),

  setFleetReport: (report: boolean, token: string) =>
    apiFetch<FleetLink>("/api/v1/system/fleet", { method: "PATCH", body: JSON.stringify({ report }) }, token),

  setFleetAgentApps: (agentApps: boolean, token: string) =>
    apiFetch<FleetLink>("/api/v1/system/fleet", { method: "PATCH", body: JSON.stringify({ agent_apps: agentApps }) }, token),

  myMeshployAccount: (token: string) => apiFetch<MyMeshployAccount>("/api/v1/me/meshploy-account", {}, token),

  linkMyMeshployAccount: (token: string) =>
    apiFetch<{ url: string }>("/api/v1/me/meshploy-account", { method: "POST" }, token),

  unlinkMyMeshployAccount: (token: string) =>
    apiFetch<void>("/api/v1/me/meshploy-account", { method: "DELETE" }, token),

  myAgentCalls: (token: string) =>
    apiFetch<{ calls: AgentCall[] }>("/api/v1/me/meshploy-account/calls", {}, token),

  unlinkFleet: (token: string) =>
    apiFetch<void>("/api/v1/system/fleet", { method: "DELETE" }, token),
}
