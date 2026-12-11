// The Go side of the app (app.go), which Wails serves as the methods of
// main.App. In a plain browser (`npm run dev`, for looking at the window)
// there is no Go side, and a stand-in with made-up spaces answers instead.

import { Call, Events } from "@wailsio/runtime"

export type Kind = "found" | "address" | "account"

export interface Space {
  id: string
  name: string
  kind: Kind
  console_url: string
  api_url: string
  headscale_url?: string
  version?: string
  ca_fingerprint?: string
  /** The person compared ca_fingerprint with the install's own; until then the app neither signs in nor joins. */
  ca_confirmed?: boolean
  org_id?: string
  /** Who an account is signed in as. */
  account_id?: string
  email?: string
  signed_in: boolean
  local: boolean
}

export interface Found {
  name: string
  host: string
  console_url: string
  api_url: string
  headscale_url?: string
  ca_fingerprint?: string
}

/** One hostname an app answers at. */
export interface Address {
  hostname: string
  url: string
  /** Answered on the space's network only. */
  internal: boolean
  /** Sends its visitors on to the app's own address. */
  redirect?: boolean
  /** Kept and not served. */
  paused?: boolean
}

/** An app: the service a space's routes lead to, with every address it answers at. */
export interface OpenApp {
  /** The service's name, or the hostname when its routes lead to no service. */
  name: string
  project: string
  named: boolean
  /** The main address, which Open uses. */
  url: string
  addresses: Address[]
  /** Every address of it is on the space's network only. */
  internal: boolean
}

/** A space's apps: those that answer, those paused at every address, and redirects to somewhere unknown. */
export interface Apps {
  open: OpenApp[]
  paused: OpenApp[]
  redirects: Address[]
}

export interface SignInStarted {
  /** Empty for an account, whose page names the app instead. */
  user_code: string
  verification_url: string
  space_id: string
}

/** A space in the window: one added directly (id), or one an account reaches. */
export interface SpaceRef {
  id?: string
  account?: string
  workspace?: string
}

/** A database the person may connect to from their machines: what to connect to and as, never its password. */
export interface Database {
  name: string
  engine: string
  version?: string
  project: string
  db_name?: string
  db_user?: string
  /** host:port on the space's network. */
  address: string
  why: string
}

/** A share made with meshploy share. */
export interface Share {
  id: string
  url: string
  hostname: string
  public: boolean
  port: number
  machine: string
  online: boolean
  with: string[]
  owner: string
  /** When it stops by itself; absent when kept until stopped. */
  ends?: string
}

export interface Shares {
  from_here: Share[]
  with_me: Share[]
}

export interface ShareForm {
  port: number
  with: string[]
  public: boolean
  name: string
  for: string
  until_stopped: boolean
}

/** What joining a space would change on this computer. */
export interface JoinCheck {
  /** Already on the space's network. */
  here: boolean
  /** The network a join takes this computer off, if any. */
  leaves?: string
  /** The computer's own Tailscale network, which stays connected (Linux). */
  keeps?: string
}

/** A workspace an account reaches: on Meshploy Cloud, or a linked server of its own. */
export interface Workspace {
  id?: string
  name: string
  kind: "cloud" | "self-hosted"
  server: string
  console_url?: string
  connected: boolean
  note?: string
}

/** One of an account's spaces on Meshploy's shared servers. */
export interface AccountSpace {
  id: string
  name: string
  address: string
  status: string
  plan: string
  /** A computer can join it now; note says why not. */
  joinable: boolean
  note?: string
}

interface Bridge {
  Spaces(): Promise<Space[]>
  Discover(): Promise<Found[]>
  /** The found install's authority, for the person to compare. Keeps nothing. */
  CheckFound(f: Found): Promise<{ fingerprint: string }>
  /** Keeps a found install, confirmed being the fingerprint the person compared. */
  AddFound(f: Found, confirmed: string): Promise<Space>
  ConfirmAuthority(id: string, fingerprint: string): Promise<void>
  /** A local install's address needs fingerprint, the one its installer printed; otherwise "". */
  AddByAddress(address: string, fingerprint: string): Promise<Space>
  Remove(id: string): Promise<void>
  SignIn(id: string): Promise<SignInStarted>
  SignOut(id: string): Promise<void>
  ConnectAccount(base: string): Promise<SignInStarted>
  Workspaces(id: string): Promise<Workspace[]>
  CachedWorkspaces(id: string): Promise<Workspace[]>
  Reach(id: string): Promise<Apps>
  Join(id: string): Promise<string>
  CheckJoin(id: string): Promise<JoinCheck>
  SpaceApps(account: string, workspace: string): Promise<Apps>
  Databases(ref: SpaceRef): Promise<Database[]>
  Shares(ref: SpaceRef): Promise<Shares>
  SharePort(ref: SpaceRef, form: ShareForm): Promise<Share>
  ExtendShare(ref: SpaceRef, shareID: string, forDuration: string, untilStopped: boolean): Promise<Share>
  StopShare(ref: SpaceRef, shareID: string): Promise<void>
  CheckJoinVia(account: string, workspace: string): Promise<JoinCheck>
  JoinVia(account: string, workspace: string): Promise<string>
  AccountSpaces(account: string): Promise<AccountSpace[]>
  CheckJoinSpace(account: string, space: string): Promise<JoinCheck>
  JoinSpace(account: string, space: string): Promise<string>
  Open(url: string): Promise<void>
}

/** Inside the app the page is served by Wails itself, on its own scheme or host. */
export const isDesktop = () => location.protocol === "wails:" || location.hostname === "wails.localhost"

export const app: Bridge = new Proxy({} as Bridge, {
  get: (_, name: keyof Bridge) => (...args: unknown[]) =>
    isDesktop()
      ? Call.ByName(`main.App.${String(name)}`, ...args)
      : (standIn[name] as (...a: unknown[]) => Promise<unknown>)(...args),
})

/**
 * Calls cb when a sign-in started from this window ends: the space it was for,
 * the space that now holds it (an account already listed takes it over), and
 * an error message, or "" when it worked.
 */
export function onSignIn(cb: (id: string, space: string, error: string) => void): () => void {
  if (isDesktop()) {
    return Events.On("signin", (e: { data: { id: string; space?: string; error: string } }) =>
      cb(e.data.id, e.data.space || e.data.id, e.data.error ?? ""))
  }
  standInListeners.push(cb)
  return () => standInListeners.splice(standInListeners.indexOf(cb), 1)
}

/** The Go side's error, as the person should read it. */
export function message(e: unknown): string {
  if (typeof e === "string") return e
  if (e instanceof Error) return e.message
  return "Something went wrong."
}

// ── Stand-in, for a browser with no Go side ─────────────────────────────────

const standInListeners: ((id: string, space: string, error: string) => void)[] = []
const fp = "5aaf1a0c253664e282dc2c335653109bfd6e1e5b14427577c5b93c6aa3e54b85"
let standInSpaces: Space[] = new URLSearchParams(location.search).has("empty")
  ? []
  : [
      { id: "s1", name: "meshbox", kind: "found", console_url: "https://192.168.50.211", api_url: "https://192.168.50.211",
        headscale_url: "https://192.168.50.211:8443", version: "0.28.0", ca_fingerprint: fp,
        ca_confirmed: !new URLSearchParams(location.search).has("unconfirmed"), org_id: "o1", signed_in: true, local: true },
      { id: "s2", name: "console.acme.dev", kind: "address", console_url: "https://console.acme.dev", api_url: "https://api.acme.dev",
        version: "0.28.0", signed_in: false, local: false },
      ...(new URLSearchParams(location.search).has("noaccount") ? [] : [
        { id: "a1", name: "Meshploy Cloud", kind: "account" as const, console_url: "https://app.meshploy.com", api_url: "https://app.meshploy.com",
          account_id: "acc1", email: "you@example.com", signed_in: true, local: false },
      ]),
    ]
const q = new URLSearchParams(location.search)
// Which space this computer is on: meshbox, unless ?nojoin.
let standInJoined: string | null = q.has("nojoin") ? null : "s1"
const refKey = (ref: SpaceRef) => ref.id ?? `${ref.account}/${ref.workspace}`
let standInShares: Share[] = [
  { id: "s1", url: "https://3000-you.internal.meshbox.internal", hostname: "3000-you.internal.meshbox.internal", public: false,
    port: 3000, machine: "this-laptop", online: true, with: ["priya@example.com", "ravi@example.com"], owner: "you",
    ends: new Date(Date.now() + 5 * 3600_000).toISOString() },
  { id: "s2", url: "https://demo-you.meshbox.example", hostname: "demo-you.meshbox.example", public: true,
    port: 8080, machine: "this-laptop", online: true, with: [], owner: "you" },
]
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))

const standIn: Bridge = {
  async Spaces() { return standInSpaces },
  async Discover() {
    await wait(900)
    return [{ name: "Meshploy on office-box", host: "office-box.local", console_url: "https://192.168.1.40", api_url: "https://192.168.1.40", ca_fingerprint: fp }]
      .filter((f) => !standInSpaces.some((s) => s.api_url === f.api_url))
  },
  async CheckFound() {
    await wait(400)
    return { fingerprint: fp }
  },
  async AddFound(f, confirmed) {
    const s: Space = { id: crypto.randomUUID(), name: f.name.replace(/^Meshploy on /, ""), kind: "found", console_url: f.console_url,
      api_url: f.api_url, version: "0.28.0", ca_fingerprint: confirmed, ca_confirmed: true, signed_in: false, local: true }
    standInSpaces = [s, ...standInSpaces]
    return s
  },
  async ConfirmAuthority(id) {
    standInSpaces = standInSpaces.map((s) => (s.id === id ? { ...s, ca_confirmed: true } : s))
  },
  async AddByAddress(address, fingerprint) {
    await wait(500)
    if (!address.includes(".")) throw `https://${address} does not answer as a Meshploy install`
    if (/^(https?:\/\/)?\d/.test(address) && !fingerprint) throw "needs-fingerprint: this install signs its own certificates"
    const host = address.replace(/^https?:\/\//, "").replace(/\/.*/, "")
    const s: Space = { id: crypto.randomUUID(), name: host, kind: "address", console_url: `https://${host}`, api_url: `https://${host}`,
      signed_in: false, local: false }
    standInSpaces = [...standInSpaces, s]
    return s
  },
  async Remove(id) { standInSpaces = standInSpaces.filter((s) => s.id !== id) },
  async SignIn(id) {
    setTimeout(() => {
      standInSpaces = standInSpaces.map((s) =>
        s.id === id ? { ...s, signed_in: true, org_id: "o1", ...(s.kind === "account" ? { account_id: "a1", email: "you@example.com" } : {}) } : s)
      standInListeners.forEach((cb) => cb(id, id, ""))
    }, 2500)
    const s = standInSpaces.find((x) => x.id === id)
    if (s?.kind === "account") return { user_code: "", verification_url: "https://app.meshploy.com/oauth/authorize", space_id: id }
    return { user_code: "KQWP-7MDX", verification_url: "https://192.168.50.211/cli/approve", space_id: id }
  },
  async ConnectAccount() {
    let s = standInSpaces.find((x) => x.kind === "account")
    if (!s) {
      s = { id: crypto.randomUUID(), name: "Meshploy Cloud", kind: "account", console_url: "https://app.meshploy.com",
        api_url: "https://app.meshploy.com", signed_in: false, local: false }
      standInSpaces = [...standInSpaces, s]
    }
    return standIn.SignIn(s.id)
  },
  async CachedWorkspaces() { return [] },
  async Workspaces() {
    await wait(600)
    return [
      { id: "l1/o1", name: "Production", kind: "cloud", server: "acme", console_url: "https://acme.meshploy.cloud", connected: true },
      { id: "l2/o2", name: "in-1.labs", kind: "self-hosted", server: "in-1.labs",
        console_url: "https://console.in-1.labs.example", connected: true },
      { id: "l3/o3", name: "staging-box", kind: "self-hosted", server: "staging-box", console_url: "https://console.staging.example",
        connected: false, note: "the server is not connected to your account right now" },
    ] as Workspace[]
  },
  async SignOut(id) { standInSpaces = standInSpaces.map((s) => (s.id === id ? { ...s, signed_in: false } : s)) },
  async Reach(id) {
    await wait(300)
    if (id !== "s1" && id !== "") return { open: [], paused: [], redirects: [] }
    const addr = (hostname: string, extra: Partial<Address> = {}) => ({ hostname, url: `https://${hostname}`, internal: false, ...extra })
    return {
      open: [
        { name: "grafana", project: "ops", named: true, url: "https://grafana.internal.meshbox.internal",
          addresses: [addr("grafana.internal.meshbox.internal", { internal: true })], internal: true },
        { name: "portfolio", project: "productivity", named: true, url: "https://pritthishnath.com",
          addresses: [addr("pritthishnath.com"), addr("pnath.in", { redirect: true }), addr("pnath.com", { redirect: true }),
            addr("www.pnath.com", { redirect: true }), addr("www.pritthishnath.com", { redirect: true }),
            addr("portfolio.meshp.pnath.com", { paused: true })], internal: false },
        { name: "printer.internal.meshbox.internal", project: "home", named: false, url: "https://printer.internal.meshbox.internal",
          addresses: [addr("printer.internal.meshbox.internal", { internal: true })], internal: true },
        { name: "umami", project: "productivity", named: true, url: "https://umami-6d5315.meshp.pnath.com",
          addresses: [addr("umami-6d5315.meshp.pnath.com")], internal: false },
      ],
      paused: [
        { name: "auth-ui", project: "productivity", named: true, url: "",
          addresses: [addr("auth-ui.meshp.pnath.com", { paused: true })], internal: false },
      ],
      redirects: [addr("old.pnath.com", { redirect: true })],
    }
  },
  async Join(id) { await wait(1200); standInJoined = id; return "" },
  async Databases(ref) {
    await wait(250)
    if (refKey(ref) === "a1/l1/o1")
      return [{ name: "main-db", engine: "postgres", version: "16", project: "store", db_name: "store", db_user: "store",
        address: "100.64.0.9:15432", why: "switched on for your machines" }]
    if (refKey(ref) !== "s1") return []
    return [
      { name: "cache", engine: "redis", version: "7", project: "ops", address: "100.64.0.1:30379", why: "you are an owner or admin of this workspace" },
      { name: "orders-db", engine: "postgres", version: "16", project: "shop", db_name: "orders", db_user: "shop",
        address: "100.64.0.1:15432", why: "switched on for your machines" },
    ]
  },
  async Shares(ref) {
    await wait(250)
    const hours = (h: number) => new Date(Date.now() + h * 3600_000).toISOString()
    const from_here = refKey(ref) === standInJoined ? standInShares : []
    if (refKey(ref) === "a1/l1/o1")
      return { from_here, with_me: [
        { id: "w2", url: "https://8000-ravi.internal.acme.meshploy.cloud", hostname: "8000-ravi.internal.acme.meshploy.cloud", public: false,
          port: 8000, machine: "ravi-mbp", online: true, with: ["you@example.com"], owner: "ravi", ends: hours(20) },
      ] }
    if (refKey(ref) !== "s1") return { from_here, with_me: [] }
    return {
      from_here,
      with_me: [
        { id: "w1", url: "https://5173-priya.internal.meshbox.internal", hostname: "5173-priya.internal.meshbox.internal", public: false,
          port: 5173, machine: "priya-laptop", online: true, with: ["you@example.com"], owner: "priya", ends: hours(2) },
      ],
    }
  },
  async SharePort(_ref, f) {
    await wait(600)
    const s: Share = { id: crypto.randomUUID(), port: f.port, machine: "this-laptop", online: true, with: f.with, owner: "you",
      public: f.public, hostname: f.public ? `${f.name || f.port}-you.meshbox.example` : `${f.port}-you.internal.meshbox.internal`, url: "",
      ends: f.until_stopped ? undefined : new Date(Date.now() + 86400_000).toISOString() }
    s.url = `https://${s.hostname}`
    standInShares = [s, ...standInShares]
    return s
  },
  async ExtendShare(_ref, id, _for, until) {
    standInShares = standInShares.map((s) => (s.id === id ? { ...s, ends: until ? undefined : new Date(Date.now() + 8 * 3600_000).toISOString() } : s))
    return standInShares.find((s) => s.id === id)!
  },
  async StopShare(_ref, id) { standInShares = standInShares.filter((s) => s.id !== id) },
  async SpaceApps(account, workspace) {
    await wait(450)
    const addr = (hostname: string, internal = false) => ({ hostname, url: `https://${hostname}`, internal })
    const app = (name: string, project: string, host: string, internal = false) =>
      ({ name, project, named: true, url: `https://${host}`, addresses: [addr(host, internal)], internal })
    if (workspace === "l2/o2") {
      // ?unreachable: this one fails, as a server that stopped answering does.
      if (q.has("unreachable")) throw "in-1.labs did not answer"
      return { open: [
        app("n8n", "automation", "n8n.in-1.labs.example"),
        app("grafana", "ops", "grafana.internal.in-1.labs.example", true),
        app("uptime-kuma", "ops", "status.in-1.labs.example"),
      ], paused: [], redirects: [] }
    }
    if (workspace === "l1/o1") {
      return { open: [
        app("storefront", "store", "shop.acme.com"),
        app("admin", "store", "admin.internal.acme.meshploy.cloud", true),
        app("api", "store", "api.acme.com"),
        app("docs", "marketing", "docs.acme.com"),
        app("metabase", "analytics", "metabase.internal.acme.meshploy.cloud", true),
      ], paused: [], redirects: [] }
    }
    return standIn.Reach(account)
  },
  async CheckJoinVia(account, workspace) {
    await wait(300)
    if (`${account}/${workspace}` === standInJoined) return { here: true }
    return { here: false, keeps: "your Tailscale network (someone.github)" }
  },
  async JoinVia(account, workspace) { await wait(1200); standInJoined = `${account}/${workspace}`; return "" },
  async AccountSpaces() {
    await wait(500)
    return [
      { id: "s1", name: "Noah's apps", address: "noah.eu.meshploy.cloud", status: "ready", plan: "free", joinable: true },
      { id: "s2", name: "Side project", address: "side.eu.meshploy.cloud", status: "pending", plan: "free", joinable: false,
        note: "this space is not ready yet" },
    ]
  },
  async CheckJoinSpace(account, space) {
    await wait(300)
    if (`${account}/${space}` === standInJoined) return { here: true }
    return { here: false, keeps: "your Tailscale network (someone.github)" }
  },
  async JoinSpace(account, space) {
    await wait(1200)
    if (new URLSearchParams(location.search).has("full")) throw new Error("this space has 1 of its 1 computers: remove one first")
    standInJoined = `${account}/${space}`
    return ""
  },
  async CheckJoin(id) {
    await wait(300)
    if (standInJoined === id) return { here: true }
    if (new URLSearchParams(location.search).has("leaves"))
      return { here: false, leaves: "your Tailscale network (someone.github)" }
    return { here: false, keeps: "your Tailscale network (someone.github)" }
  },
  async Open(url) { window.open(url, "_blank") },
}
