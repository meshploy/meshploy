import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import { ArrowUpRight, Check, ChevronRight, Cloud, House, Laptop, Loader2, Lock, Plus, RefreshCw, Router, Search, ShieldCheck, TriangleAlert, Wifi, X } from "lucide-react"
import { app, message, onSignIn } from "./api"
import type { AccountSpace, Address, Apps, Database, Found, JoinCheck, OpenApp, Share, ShareForm, Shares, SignInStarted, Space, SpaceRef, Workspace } from "./api"

const cn = (...c: (string | false | undefined)[]) => c.filter(Boolean).join(" ")

/**
 * What the window shows: Home, a space in the list, or a space an account
 * reaches. join asks to join the space as soon as its page opens (Home's Join).
 */
type Selection = { t: "home" } | { t: "space"; id: string; join?: boolean } | { t: "via"; account: string; ws: string; join?: boolean }

/** An account's spaces as last asked: null while asking, a string when asking failed. */
type Reach = Record<string, Workspace[] | null | string>

// The app's one window: the spaces this computer uses. With none yet, the
// first run's three ways in; with some, the sidebar's three sections (found on
// this network, spaces, accounts with their spaces) and the chosen one.
export default function App() {
  const [spaces, setSpaces] = useState<Space[] | null>(null)
  const [found, setFound] = useState<Found[]>([])
  const [scanning, setScanning] = useState(false)
  const [selected, setSelected] = useState<Selection | null>(null)
  const [reach, setReach] = useState<Reach>({})
  const [adding, setAdding] = useState(false)
  const [signingIn, setSigningIn] = useState<{ space: Space; started: SignInStarted } | null>(null)
  const [confirming, setConfirming] = useState<{ f: Found; fingerprint: string } | null>(null)
  const [error, setError] = useState("")

  const loadReach = useCallback(async (list: Space[]) => {
    for (const a of list.filter((s) => s.kind === "account" && s.signed_in)) {
      setReach((r) => ({ ...r, [a.id]: r[a.id] && typeof r[a.id] !== "string" ? r[a.id] : null }))
      // What the account last answered shows at once; the fresh answer
      // replaces it when it comes.
      app.CachedWorkspaces(a.id).then((cached) => {
        if (cached.length > 0) setReach((r) => (r[a.id] === null ? { ...r, [a.id]: cached } : r))
      })
      app.Workspaces(a.id).then(
        (ws) => {
          setReach((r) => ({ ...r, [a.id]: ws }))
          // An account signed in before its email could be asked for learns
          // it while its spaces load.
          if (!a.email) app.Spaces().then(setSpaces)
        },
        (e) => setReach((r) => ({ ...r, [a.id]: message(e) })),
      )
    }
  }, [])

  const reload = useCallback(async () => {
    const list = await app.Spaces()
    setSpaces(list)
    setSelected((s) => {
      if (s?.t === "space" && list.some((x) => x.id === s.id)) return s
      if (s?.t === "via" && list.some((x) => x.id === s.account && x.signed_in)) return s
      return list.length > 0 ? { t: "home" } : null
    })
    loadReach(list)
  }, [loadReach])

  const scan = useCallback(async () => {
    setScanning(true)
    try {
      setFound(await app.Discover())
    } catch (e) {
      setError(message(e))
    } finally {
      setScanning(false)
    }
  }, [])

  useEffect(() => {
    reload()
    scan()
  }, [reload, scan])

  useEffect(
    () =>
      onSignIn((id, space, err) => {
        setSigningIn((s) => (s?.space.id === id ? null : s))
        if (err) setError(err)
        else setSelected({ t: "space", id: space })
        reload()
      }),
    [reload],
  )

  // A found install is kept only once the person has compared its
  // authority's fingerprint with the one the install itself shows them:
  // anyone on the network can announce one.
  const addFound = async (f: Found) => {
    setError("")
    try {
      const { fingerprint } = await app.CheckFound(f)
      setConfirming({ f, fingerprint })
    } catch (e) {
      setError(message(e))
    }
  }
  const keepFound = async () => {
    if (!confirming) return
    const { f, fingerprint } = confirming
    try {
      const s = await app.AddFound(f, fingerprint)
      setConfirming(null)
      setFound((all) => all.filter((x) => x.api_url !== f.api_url))
      await reload()
      setSelected({ t: "space", id: s.id })
    } catch (e) {
      setConfirming(null)
      setError(message(e))
    }
  }

  const signIn = async (space: Space) => {
    setError("")
    try {
      setSigningIn({ space, started: await app.SignIn(space.id) })
    } catch (e) {
      setError(message(e))
    }
  }

  const addAccount = async () => {
    setError("")
    try {
      const started = await app.ConnectAccount("")
      const list = await app.Spaces()
      setSpaces(list)
      setSelected({ t: "space", id: started.space_id })
      const space = list.find((x) => x.id === started.space_id)
      if (space) setSigningIn({ space, started })
    } catch (e) {
      setError(message(e))
    }
  }

  if (spaces === null) return null
  const installs = spaces.filter((s) => s.kind !== "account")
  const accounts = spaces.filter((s) => s.kind === "account")
  const current = selected?.t === "space" ? spaces.find((s) => s.id === selected.id) : undefined
  const via = selected?.t === "via" ? viaOf(spaces, reach, selected) : undefined

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-14 shrink-0 items-center gap-2.5 border-b border-border px-5">
        <img src="/favicon.svg" alt="" className="size-6" />
        <span className="font-semibold tracking-tight">Meshploy</span>
      </header>

      {error && (
        <div role="alert" className="flex items-start justify-between gap-3 border-b border-destructive/30 bg-destructive/10 px-5 py-2.5 text-sm">
          <span className="selectable">{error}</span>
          <button onClick={() => setError("")} aria-label="Dismiss" className="text-muted-foreground hover:text-foreground">
            <X className="size-4" />
          </button>
        </div>
      )}

      {spaces.length === 0 ? (
        <FirstRun found={found} scanning={scanning} onScan={scan} onAdd={addFound} onAddress={() => setAdding(true)} onCloud={addAccount} />
      ) : (
        <div className="grid min-h-0 flex-1 grid-cols-[300px_minmax(0,1fr)]">
          <aside className="min-h-0 space-y-5 overflow-y-auto border-r border-border p-3">
            <Row icon={House} title="Home" sub="everything you can open" active={selected?.t === "home"}
              onClick={() => setSelected({ t: "home" })} />
            <Section title="On this network" action={
              <IconButton label="Look on this network again" onClick={scan} disabled={scanning}>
                <RefreshCw className={cn("size-3.5", scanning && "animate-spin")} />
              </IconButton>
            }>
              {found.length > 0 ? (
                <div className="space-y-1.5">{found.map((f) => <FoundRow key={f.api_url} f={f} onAdd={() => addFound(f)} />)}</div>
              ) : (
                <p className="px-2 text-xs text-muted-foreground">{scanning ? "Listening…" : "Nothing new announced here."}</p>
              )}
            </Section>

            <Section title="Spaces" action={
              <IconButton label="Add a space by its address" onClick={() => setAdding(true)}><Plus className="size-4" /></IconButton>
            }>
              {installs.length > 0 ? (
                <ul className="space-y-0.5">
                  {installs.map((s) => (
                    <li key={s.id}>
                      <Row icon={s.kind === "found" ? Router : Lock} title={s.name} sub={hostOf(s.console_url)} dot={s.signed_in && !unconfirmed(s)}
                        active={selected?.t === "space" && selected.id === s.id} onClick={() => setSelected({ t: "space", id: s.id })} />
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="px-2 text-xs text-muted-foreground">Add one found above, or by its address.</p>
              )}
            </Section>

            <Section title="Accounts" action={
              <IconButton label="Sign in to another account" onClick={addAccount}><Plus className="size-4" /></IconButton>
            }>
              {accounts.length > 0 ? (
                <ul className="space-y-0.5">
                  {accounts.map((a) => {
                    const ws = reach[a.id]
                    return (
                      <li key={a.id}>
                        <Row icon={Cloud} title={a.name} sub={a.email || hostOf(a.console_url)} dot={a.signed_in}
                          active={selected?.t === "space" && selected.id === a.id} onClick={() => setSelected({ t: "space", id: a.id })} />
                        {a.signed_in && Array.isArray(ws) && ws.length > 0 && (
                          <ul className="ml-[22px] space-y-0.5 border-l border-border pl-2">
                            {ws.map((w) => (
                              <li key={w.id ?? w.server} title={w.id ? undefined : unreachable(w)}>
                                <Row compact icon={w.kind === "cloud" ? Cloud : Router} title={w.name} sub={hostOf(w.console_url ?? w.server)}
                                  muted={!w.id || !w.connected} disabled={!w.id}
                                  active={selected?.t === "via" && selected.account === a.id && selected.ws === w.id}
                                  onClick={() => w.id && setSelected({ t: "via", account: a.id, ws: w.id })} />
                              </li>
                            ))}
                          </ul>
                        )}
                      </li>
                    )
                  })}
                </ul>
              ) : (
                <p className="px-2 text-xs text-muted-foreground">Meshploy Cloud brings every space your account reaches.</p>
              )}
            </Section>
          </aside>
          <main className="min-h-0 overflow-y-auto">
            {selected?.t === "home" ? (
              <Home spaces={spaces} reach={reach} onError={setError} onSignIn={signIn} onPick={setSelected} />
            ) : current?.kind === "account" ? (
              <AccountDetail key={current.id} space={current} workspaces={reach[current.id]} onSignIn={() => signIn(current)}
                onReload={() => loadReach([current])} onChanged={reload}
                onPick={(ws) => setSelected({ t: "via", account: current.id, ws })} />
            ) : current ? (
              <InstallDetail key={current.id} target={directTarget(current, () => signIn(current), reload)} onError={setError}
                askJoinFirst={selected?.t === "space" && selected.join} />
            ) : via ? (
              <InstallDetail key={`${via.account.id}/${via.ws.id}`} target={viaTarget(via.account, via.ws)} onError={setError}
                askJoinFirst={selected?.t === "via" && selected.join} />
            ) : null}
          </main>
        </div>
      )}

      {adding && <AddByAddress onClose={() => setAdding(false)} onAdded={async (s) => { setAdding(false); await reload(); setSelected({ t: "space", id: s.id }) }} />}
      {signingIn && <SigningIn {...signingIn} onCancel={() => setSigningIn(null)} />}
      {confirming && (
        <CompareFingerprint name={confirming.f.name.replace(/^Meshploy on /, "")} host={confirming.f.host || hostOf(confirming.f.console_url)}
          fingerprint={confirming.fingerprint} onConfirm={keepFound} onCancel={() => setConfirming(null)} />
      )}
    </div>
  )
}

function viaOf(spaces: Space[], reach: Reach, sel: { account: string; ws: string }) {
  const account = spaces.find((s) => s.id === sel.account)
  const list = reach[sel.account]
  const ws = Array.isArray(list) ? list.find((w) => w.id === sel.ws) : undefined
  return account && ws ? { account, ws } : undefined
}

/** Why the account cannot open a space it lists, in its own words when it gave them. */
function unreachable(w: Workspace) {
  if (!w.connected) return "your account cannot reach this server right now"
  return w.note ? `cannot open it: ${w.note}` : "cannot open it right now"
}

function capitalise(s: string) {
  return s.charAt(0).toUpperCase() + s.slice(1)
}

function hostOf(u: string) {
  return u.replace(/^https?:\/\//, "").replace(/\/.*$/, "")
}

function Section({ title, action, children }: { title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <section>
      <div className="flex h-7 items-center justify-between px-2 pb-1">
        <h2 className="text-xs font-medium text-muted-foreground">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  )
}

function IconButton({ label, onClick, disabled, children }: { label: string; onClick: () => void; disabled?: boolean; children: React.ReactNode }) {
  return (
    <button onClick={onClick} disabled={disabled} title={label} aria-label={label}
      className="grid size-6 place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50">
      {children}
    </button>
  )
}

function Row(props: {
  icon: typeof Wifi
  title: string
  sub: string
  active: boolean
  onClick: () => void
  dot?: boolean
  muted?: boolean
  compact?: boolean
  disabled?: boolean
}) {
  const Icon = props.icon
  return (
    <button onClick={props.onClick} disabled={props.disabled}
      className={cn("flex w-full items-center gap-3 rounded-lg px-2.5 text-left transition-colors", props.compact ? "py-1.5" : "py-2",
        props.active ? "bg-accent" : !props.disabled && "hover:bg-accent/60", props.muted && "opacity-60", props.disabled && "cursor-default")}>
      <span className={cn("grid shrink-0 place-items-center rounded-md bg-secondary text-muted-foreground", props.compact ? "size-6" : "size-8")}>
        <Icon className={props.compact ? "size-3.5" : "size-4"} />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-medium">{props.title}</span>
        <span className="block truncate font-mono text-[11px] text-muted-foreground">{props.sub}</span>
      </span>
      {props.dot && <span className="size-1.5 shrink-0 rounded-full bg-ok" title="Signed in" />}
    </button>
  )
}

function FoundRow({ f, onAdd }: { f: Found; onAdd: () => void }) {
  const [busy, setBusy] = useState(false)
  return (
    <div className="flex items-center gap-3 rounded-lg border border-dashed border-border px-2.5 py-2">
      <span className="grid size-8 shrink-0 place-items-center rounded-md bg-secondary text-next">
        <Wifi className="size-4" />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-medium">{f.name.replace(/^Meshploy on /, "")}</span>
        <span className="block truncate font-mono text-[11px] text-muted-foreground">{f.host || hostOf(f.console_url)}</span>
      </span>
      <button disabled={busy} onClick={async () => { setBusy(true); await onAdd(); setBusy(false) }} className="btn-small">
        {busy ? <Loader2 className="size-3.5 animate-spin" /> : "Add"}
      </button>
    </div>
  )
}

function FirstRun(props: {
  found: Found[]
  scanning: boolean
  onScan: () => void
  onAdd: (f: Found) => void
  onAddress: () => void
  onCloud: () => void
}) {
  return (
    <div className="mx-auto w-full max-w-4xl flex-1 overflow-y-auto px-8 pt-12 pb-10">
      <h1 className="text-2xl font-semibold tracking-tight">Where are your apps?</h1>
      <p className="mt-2 max-w-[60ch] text-muted-foreground">
        Add a Meshploy server, sign in to Meshploy Cloud, or run Meshploy on this computer. You can add more later.
      </p>
      <div className="mt-8 grid gap-4 md:grid-cols-3">
        <Card icon={Router} title="A Meshploy server" accent action={
          <IconButton label="Look on this network again" onClick={props.onScan} disabled={props.scanning}>
            <RefreshCw className={cn("size-3.5", props.scanning && "animate-spin")} />
          </IconButton>
        }>
          {props.found.length > 0 ? (
            <div className="space-y-2">
              <p className="text-xs text-muted-foreground">Found on this network</p>
              {props.found.map((f) => <FoundRow key={f.api_url} f={f} onAdd={() => props.onAdd(f)} />)}
            </div>
          ) : (
            <p className="text-sm text-muted-foreground">
              {props.scanning ? "Listening on this network…" : "None announced itself on this network."}
            </p>
          )}
          <button onClick={props.onAddress} className="btn-ghost mt-auto self-start">
            <Plus className="size-3.5" /> Add by address
          </button>
        </Card>
        <Card icon={Cloud} title="Meshploy Cloud">
          <p className="text-sm text-muted-foreground">
            Your Cloud spaces, and the servers of your own linked to your account. You approve this app in your browser.
          </p>
          <button onClick={props.onCloud} className="btn-ghost mt-auto self-start">Sign in to Meshploy Cloud</button>
        </Card>
        <Card icon={Laptop} title="On this computer">
          <p className="text-sm text-muted-foreground">
            A private Meshploy for this network, in a small Linux machine the app runs. Needs administrator rights, a few GB of
            disk and memory, and is offline while this computer sleeps.
          </p>
          <p className="mt-auto text-xs text-muted-foreground">Not in this version of the app yet.</p>
        </Card>
      </div>
    </div>
  )
}

function Card({ icon: Icon, title, accent, action, children }: {
  icon: typeof Wifi
  title: string
  accent?: boolean
  action?: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <section className={cn("flex min-h-64 flex-col gap-3 rounded-xl border bg-card p-5", accent ? "border-primary/40" : "border-border")}>
      <div className="flex items-start justify-between">
        <span className={cn("grid size-9 place-items-center rounded-lg bg-secondary", accent ? "text-primary" : "text-muted-foreground")}>
          <Icon className="size-[18px]" />
        </span>
        {action}
      </div>
      <h2 className="font-semibold">{title}</h2>
      {children}
    </section>
  )
}

// ── A space: added directly, or reached through an account ─────────────────

/** A space as its detail shows it, whichever way it came into the app. */
interface Target {
  kicker: string
  name: string
  address: string
  version?: string
  consoleUrl: string
  signedIn: boolean
  local: boolean
  caFingerprint?: string
  /** Its authority is not yet compared with the install's own: no sign-in, no join. */
  unconfirmed?: boolean
  confirm?(): Promise<void>
  ref: SpaceRef
  reach(): Promise<Apps>
  checkJoin(): Promise<JoinCheck>
  join(): Promise<string>
  signIn?(): void
  signOut?(): Promise<void>
  remove?(): Promise<void>
}

/** A space trusting an authority of its own that the person has not compared yet. */
const unconfirmed = (s: Space) => s.local && !s.ca_confirmed

const KIND_LABEL = { found: "On this network", address: "Added by address", account: "Account" } as const

function directTarget(s: Space, signIn: () => void, changed: () => void): Target {
  return {
    kicker: KIND_LABEL[s.kind], name: s.name, address: hostOf(s.console_url), version: s.version, consoleUrl: s.console_url,
    signedIn: s.signed_in, local: s.local, caFingerprint: s.ca_fingerprint, ref: { id: s.id },
    unconfirmed: unconfirmed(s), confirm: async () => { await app.ConfirmAuthority(s.id, s.ca_fingerprint ?? ""); changed() },
    reach: () => app.Reach(s.id), checkJoin: () => app.CheckJoin(s.id), join: () => app.Join(s.id),
    signIn, signOut: async () => { await app.SignOut(s.id); changed() }, remove: async () => { await app.Remove(s.id); changed() },
  }
}

function viaTarget(account: Space, w: Workspace): Target {
  const host = hostOf(w.console_url ?? "")
  return {
    kicker: `Through ${account.name}${account.email ? ` · ${account.email}` : ""}`, name: w.name,
    address: host || w.server, consoleUrl: w.console_url ?? "", signedIn: w.connected, local: false,
    ref: { account: account.id, workspace: w.id },
    reach: () => app.SpaceApps(account.id, w.id!), checkJoin: () => app.CheckJoinVia(account.id, w.id!),
    join: () => app.JoinVia(account.id, w.id!),
  }
}

function InstallDetail({ target, onError, askJoinFirst }: { target: Target; onError: (e: string) => void; askJoinFirst?: boolean }) {
  const [apps, setApps] = useState<Apps | null>(null)
  const [joining, setJoining] = useState<"checking" | "ask" | "running" | null>(null)
  const [check, setCheck] = useState<JoinCheck | null>(null)
  const [databases, setDatabases] = useState<Database[] | null>(null)
  const [shares, setShares] = useState<Shares | null>(null)
  const loadShares = useCallback(() => {
    app.Shares(target.ref).then(setShares, (e) => onError(message(e)))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target.ref.id, target.ref.account, target.ref.workspace, onError])

  useEffect(() => {
    if (!target.signedIn || target.unconfirmed) return
    target.reach().then(setApps, (e) => onError(message(e)))
    app.Databases(target.ref).then(setDatabases, () => setDatabases([]))
    loadShares()
    target.checkJoin().then(setCheck, () => setCheck(null))
    // The target is rebuilt each render; its key remounts this for another space.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target.signedIn])

  const askJoin = async () => {
    setJoining("checking")
    try {
      setCheck(await target.checkJoin())
      setJoining("ask")
    } catch (e) {
      setJoining(null)
      onError(message(e))
    }
  }

  // Home's Join lands here, on the question the join asks.
  const asked = useRef(false)
  useEffect(() => {
    if (askJoinFirst && check && !check.here && !asked.current) {
      asked.current = true
      setJoining("ask")
    }
  }, [askJoinFirst, check])

  const join = async () => {
    setJoining("running")
    try {
      await target.join()
      setCheck(await target.checkJoin())
      setJoining(null)
    } catch (e) {
      setJoining(null)
      onError(message(e))
    }
  }

  return (
    <div className="px-8 pt-8 pb-10">
      <p className="text-xs text-muted-foreground">{target.kicker}</p>
      <h1 className="mt-1 text-xl font-semibold tracking-tight">{target.name}</h1>
      <p className="selectable mt-1 font-mono text-[13px] text-muted-foreground">
        {target.address}
        {target.version && <span> · {target.version}</span>}
      </p>

      {target.unconfirmed ? (
        <CheckAuthority target={target} onError={onError} />
      ) : (
      <div className="mt-5 flex flex-wrap items-center gap-2">
        {target.signedIn ? (
          target.signIn && (
            <span className="mr-2 flex items-center gap-1.5 text-sm text-ok">
              <Check className="size-4" /> Signed in
            </span>
          )
        ) : target.signIn ? (
          <button onClick={target.signIn} className="btn-primary">Sign in</button>
        ) : (
          <span className="mr-2 text-sm text-muted-foreground">Not reachable through your account right now</span>
        )}
        {target.consoleUrl && (
          <button onClick={() => app.Open(target.consoleUrl)} className="btn-ghost">
            Open console <ArrowUpRight className="size-3.5" />
          </button>
        )}
        {target.signedIn && check && !check.here && (
          <button onClick={askJoin} disabled={joining !== null} className="btn-ghost">
            {joining === "checking" ? <Loader2 className="size-4 animate-spin" /> : <Laptop className="size-4" />} Join this computer
          </button>
        )}
      </div>
      )}

      {target.local && !target.unconfirmed && (
        <p className="mt-4 max-w-[64ch] text-xs leading-relaxed text-muted-foreground">
          Its certificates come from its own authority, which the app trusts for this space alone. You compared its
          fingerprint (<span className="selectable font-mono">{target.caFingerprint?.slice(0, 16)}…</span>) with the one
          the install shows.
        </p>
      )}

      {check?.here && (
        <p className="mt-4 flex items-center gap-2 text-sm text-ok">
          <Check className="size-4" /> This computer is on {target.name}'s network.
        </p>
      )}

      {(joining === "ask" || joining === "running") && check && !check.here && (
        <div className={cn("mt-5 max-w-[64ch] rounded-xl border bg-card p-4 text-sm", check.leaves ? "border-warn/50" : "border-border")}>
          {check.leaves && (
            <p className="mb-3 flex items-start gap-2 font-medium">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warn" />
              <span>
                This computer is on {check.leaves}. Joining {target.name} takes it off that network: its machines and apps stop
                answering from here until you join it again.
              </span>
            </p>
          )}
          <p>
            This computer joins {target.name}'s private network as a machine of yours, so its apps open by name from here.
            {target.local && " It also trusts the space's certificate authority for the whole computer."}
            {check.keeps && ` ${capitalise(check.keeps)} stays connected.`} Your system asks you to allow it.
          </p>
          <div className="mt-3 flex gap-2">
            <button onClick={join} disabled={joining === "running"} className="btn-primary">
              {joining === "running" ? <Loader2 className="size-4 animate-spin" /> : check.leaves ? "Leave it and join" : "Join"}
            </button>
            <button onClick={() => setJoining(null)} disabled={joining === "running"} className="btn-ghost">Cancel</button>
          </div>
        </div>
      )}

      {!target.unconfirmed && (<>
      <section className="mt-8">
        <h2 className="text-sm font-medium">Apps</h2>
        {!target.signedIn ? (
          <p className="mt-2 text-sm text-muted-foreground">{target.signIn ? "Sign in to see them." : "Your account cannot reach it right now."}</p>
        ) : apps === null ? (
          <Loader2 className="mt-3 size-4 animate-spin text-muted-foreground" />
        ) : apps.open.length === 0 && apps.paused.length === 0 && apps.redirects.length === 0 ? (
          <p className="mt-2 text-sm text-muted-foreground">None yet. Apps get an address in the console, under Routes.</p>
        ) : (
          <>
            {apps.open.length > 0 ? (
              <AppList apps={apps.open} notJoined={check?.here === false} />
            ) : (
              <p className="mt-2 text-sm text-muted-foreground">Every app here is paused.</p>
            )}
            {apps.paused.length > 0 && <PausedApps apps={apps.paused} />}
            {apps.redirects.length > 0 && <Redirects addresses={apps.redirects} />}
          </>
        )}
      </section>

      {target.signedIn && databases !== null && databases.length > 0 && (
        <section className="mt-8">
          <h2 className="text-sm font-medium">Databases</h2>
          <DatabaseList databases={databases} notJoined={check?.here === false} />
        </section>
      )}

      {target.signedIn && shares !== null && (
        <SharedFromHere target={target} shares={shares.from_here} joined={check?.here === true}
          onChanged={loadShares} onError={onError} />
      )}

      {target.signedIn && shares !== null && shares.with_me.length > 0 && (
        <section className="mt-8">
          <h2 className="text-sm font-medium">Shared with you</h2>
          <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
            {shares.with_me.map((sh) => <WithMeRow key={sh.id} sh={sh} away={check?.here === false} />)}
          </ul>
        </section>
      )}
      </>)}

      {(target.signOut || target.remove) && (
        <div className="mt-10 flex gap-4 border-t border-border pt-4 text-sm">
          {target.signedIn && target.signOut && (
            <button onClick={target.signOut} className="text-muted-foreground hover:text-foreground">Sign out</button>
          )}
          {target.remove && (
            <button onClick={target.remove} className="text-muted-foreground hover:text-destructive">Remove from this app</button>
          )}
        </div>
      )}
    </div>
  )
}

/** How long until a share stops by itself, in words. */
function endsIn(ends?: string) {
  if (!ends) return "until stopped"
  const mins = Math.round((new Date(ends).getTime() - Date.now()) / 60_000)
  if (mins <= 0) return "ending now"
  if (mins < 60) return `ends in ${mins} min`
  const hours = Math.round(mins / 60)
  if (hours < 48) return `ends in ${hours} h`
  return `ends in ${Math.round(hours / 24)} days`
}

/** Extending gives a share a new end from now: what is left of it and 8 hours more, a share's most being 30 days. */
function extended(ends: string) {
  const left = Math.max(0, new Date(ends).getTime() - Date.now()) / 60_000
  return `${Math.min(Math.round(left) + 8 * 60, 30 * 24 * 60)}m`
}

const ENGINE = { postgres: "PostgreSQL", mysql: "MySQL", redis: "Redis", mongodb: "MongoDB" } as Record<string, string>

/** A database as Home lists it: tagged with its space, and whether this computer is off that space's network. */
type TaggedDatabase = Database & { space?: string; spaceKey?: string; away?: boolean }

function DatabaseList({ databases, notJoined }: { databases: TaggedDatabase[]; notJoined: boolean }) {
  const [copied, setCopied] = useState("")
  const copy = async (text: string) => {
    await navigator.clipboard.writeText(text)
    setCopied(text)
    setTimeout(() => setCopied(""), 1500)
  }
  return (
    <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
      {databases.map((d) => (
        <li key={`${d.spaceKey ?? ""}/${d.project}/${d.name}`} className="flex items-center gap-3 px-4 py-2.5">
          <span className="min-w-0 flex-1">
            <span className="flex items-baseline gap-2">
              <span className="truncate text-sm font-medium">{d.name}</span>
              <span className="shrink-0 text-xs text-muted-foreground">
                {ENGINE[d.engine] ?? d.engine}{d.version && ` ${d.version}`} · {d.space && `${d.space} · `}{d.project}
              </span>
            </span>
            <span className="mt-0.5 flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground">
              <span className="selectable font-mono text-[12px]">{d.address}</span>
              {d.db_name && <span>· database <span className="font-mono">{d.db_name}</span></span>}
              {d.db_user && <span>· user <span className="font-mono">{d.db_user}</span></span>}
            </span>
            {(d.away ?? notJoined) && <span className="mt-0.5 block text-xs text-muted-foreground">Join this computer to connect</span>}
          </span>
          <button onClick={() => copy(d.address)} className="btn-small">
            {copied === d.address ? <><Check className="size-3" /> Copied</> : "Copy address"}
          </button>
        </li>
      ))}
    </ul>
  )
}

function SharedFromHere(props: { target: Target; shares: Share[]; joined: boolean; onChanged: () => void; onError: (e: string) => void }) {
  const { target, shares, joined } = props
  const [form, setForm] = useState(false)
  return (
    <section className="mt-8">
      <div className="flex items-center justify-between">
        <h2 className="text-sm font-medium">Shared from this computer</h2>
        {joined && (
          <button onClick={() => setForm(true)} className="btn-ghost">
            <Plus className="size-4" /> Share a port
          </button>
        )}
      </div>
      {!joined ? (
        <p className="mt-2 text-sm text-muted-foreground">Join this computer to share from it.</p>
      ) : shares.length === 0 ? (
        <p className="mt-2 max-w-[64ch] text-sm text-muted-foreground">
          Nothing yet. Share something running here, such as localhost:3000, with people in {target.name} or, where allowed, with anyone.
        </p>
      ) : (
        <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
          {shares.map((sh) => (
            <FromHereRow key={sh.id} sh={sh} target={target} onChanged={props.onChanged} onError={props.onError} />
          ))}
        </ul>
      )}
      {form && <SharePortDialog target={target} onClose={() => setForm(false)} onShared={() => { setForm(false); props.onChanged() }} />}
    </section>
  )
}

/** A share made from this computer, with what can be done to it. space names its space where several are listed together. */
function FromHereRow(props: { sh: Share; target: Target; space?: string; onChanged: () => void; onError: (e: string) => void }) {
  const { sh, target } = props
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)
  const act = async (f: () => Promise<unknown>) => {
    setBusy(true)
    try {
      await f()
      props.onChanged()
    } catch (e) {
      props.onError(message(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <li className="flex items-center gap-3 px-4 py-2.5">
      <span className="min-w-0 flex-1">
        <span className="flex items-baseline gap-2">
          <span className="text-sm font-medium">localhost:{sh.port}</span>
          {sh.public && <span className="text-xs text-warn">public</span>}
          {props.space && <span className="truncate text-xs text-muted-foreground">{props.space}</span>}
        </span>
        <span className="mt-0.5 block truncate"><AddressLink a={sh} /></span>
        <span className="text-xs text-muted-foreground">
          {sh.public ? "anyone with the link" : sh.with.length > 0 ? `${sh.with.map((w) => w.split("@")[0]).join(", ")} can open` : "only you"}
          {" · "}{endsIn(sh.ends)}
        </span>
      </span>
      <div className="flex shrink-0 gap-1.5">
        <button className="btn-small" onClick={async () => { await navigator.clipboard.writeText(sh.url); setCopied(true); setTimeout(() => setCopied(false), 1500) }}>
          {copied ? "Copied" : "Copy link"}
        </button>
        {sh.ends && (
          <button className="btn-small" disabled={busy} onClick={() => act(() => app.ExtendShare(target.ref, sh.id, extended(sh.ends!), false))}>
            Extend
          </button>
        )}
        <button className="btn-small" disabled={busy} onClick={() => act(() => app.StopShare(target.ref, sh.id))}>
          Stop
        </button>
      </div>
    </li>
  )
}

/** A share someone made with you. away: this computer is not on its space's network, so only a public one opens. */
function WithMeRow({ sh, away, space }: { sh: Share; away: boolean; space?: string }) {
  const blocked = away && !sh.public
  return (
    <li className="flex items-center gap-3 px-4 py-2.5">
      <span className="min-w-0 flex-1">
        <span className="block truncate font-mono text-[13px]">{sh.hostname}</span>
        <span className="text-xs text-muted-foreground">
          {space && <>{space} · </>}from {sh.owner}'s {sh.machine} · {endsIn(sh.ends)}
          {!sh.online && " · not answering right now"}
        </span>
      </span>
      <button onClick={() => app.Open(sh.url)} disabled={blocked} title={blocked ? "Join this computer to open" : undefined} className="btn-small">
        Open <ArrowUpRight className="size-3" />
      </button>
    </li>
  )
}

const LIFETIMES = [
  { label: "1 hour", value: "1h" },
  { label: "8 hours", value: "8h" },
  { label: "1 day", value: "24h" },
  { label: "7 days", value: "7d" },
  { label: "Until stopped", value: "" },
]

function SharePortDialog({ target, onClose, onShared }: { target: Target; onClose: () => void; onShared: (s: Share) => void }) {
  const [port, setPort] = useState("3000")
  const [who, setWho] = useState<"people" | "public">("people")
  const [people, setPeople] = useState("")
  const [name, setName] = useState("")
  const [life, setLife] = useState("24h")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError("")
    const form: ShareForm = {
      port: Number(port), public: who === "public", name: who === "public" ? name.trim() : "",
      with: who === "people" ? people.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean) : [],
      for: life, until_stopped: life === "",
    }
    try {
      onShared(await app.SharePort(target.ref, form))
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  const field = "mt-1.5 w-full rounded-lg border border-border bg-background px-3 py-2 text-sm outline-none focus:border-ring"
  return (
    <Dialog title={`Share a port of this computer in ${target.name}`} onClose={onClose}>
      <form onSubmit={submit} className="mt-4 space-y-4">
        <div>
          <label htmlFor="port" className="text-sm text-muted-foreground">Port on this computer</label>
          <div className="mt-1.5 flex items-center gap-2 font-mono text-sm">
            <span className="text-muted-foreground">localhost:</span>
            <input id="port" autoFocus inputMode="numeric" value={port} onChange={(e) => setPort(e.target.value.replace(/\D/g, ""))}
              className="w-24 rounded-lg border border-border bg-background px-3 py-2 outline-none focus:border-ring" />
          </div>
        </div>
        <fieldset>
          <legend className="text-sm text-muted-foreground">Who can open it</legend>
          <div className="mt-1.5 grid grid-cols-2 gap-2">
            {([["people", "People in this space", "On its network, the people you name"], ["public", "Anyone with the link", "On the internet, where the space allows it"]] as const).map(([v, t, d]) => (
              <button type="button" key={v} onClick={() => setWho(v)} aria-pressed={who === v}
                className={cn("rounded-lg border p-3 text-left text-sm", who === v ? "border-primary/60 bg-accent" : "border-border hover:bg-accent/50")}>
                <span className="block font-medium">{t}</span>
                <span className="mt-0.5 block text-xs text-muted-foreground">{d}</span>
              </button>
            ))}
          </div>
        </fieldset>
        {who === "people" ? (
          <div>
            <label htmlFor="people" className="text-sm text-muted-foreground">Their emails <span className="text-xs">(you can always open it)</span></label>
            <input id="people" value={people} onChange={(e) => setPeople(e.target.value)} placeholder="priya@team.com, ravi@team.com" className={field} />
          </div>
        ) : (
          <div>
            <label htmlFor="sname" className="text-sm text-muted-foreground">Name in the address</label>
            <input id="sname" value={name} onChange={(e) => setName(e.target.value.toLowerCase())} placeholder="demo" className={cn(field, "font-mono")} />
          </div>
        )}
        <div>
          <span className="text-sm text-muted-foreground">How long</span>
          <div className="mt-1.5 flex flex-wrap gap-1.5">
            {LIFETIMES.map((l) => (
              <button type="button" key={l.label} onClick={() => setLife(l.value)} aria-pressed={life === l.value}
                className={cn("rounded-md border px-2.5 py-1 text-xs", life === l.value ? "border-primary/60 bg-accent text-foreground" : "border-border text-muted-foreground hover:text-foreground")}>
                {l.label}
              </button>
            ))}
          </div>
        </div>
        {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="btn-ghost">Cancel</button>
          <button type="submit" disabled={busy || !port} className="btn-primary">
            {busy ? <Loader2 className="size-4 animate-spin" /> : "Share"}
          </button>
        </div>
      </form>
    </Dialog>
  )
}

/** Opens a page in the person's browser. */
function AddressLink({ a }: { a: { hostname: string; url: string } }) {
  return (
    <button onClick={() => app.Open(a.url)} className="selectable font-mono text-[12px] text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
      {a.hostname}
    </button>
  )
}

/** An app as Home lists it: tagged with its space, and whether this computer is off that space's network. */
type TaggedApp = OpenApp & { space?: string; spaceKey?: string; away?: boolean }

function AppList({ apps, notJoined, paused }: { apps: TaggedApp[]; notJoined: boolean; paused?: boolean }) {
  return (
    <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
      {apps.map((a) => {
        // An app on the space's network alone opens only from a computer on it.
        const blocked = !paused && a.internal && (a.away ?? notJoined)
        const own = a.addresses.filter((ad) => !ad.redirect && !ad.paused)
        const also = a.addresses.filter((ad) => ad.redirect && !ad.paused)
        const off = a.addresses.filter((ad) => ad.paused)
        // An app named by its only address needs the address line no more.
        const ownLine = a.named || own.length > 1
        return (
          <li key={`${a.spaceKey ?? ""}/${a.project}/${a.name}`} className={cn("flex items-center gap-3 px-4 py-2.5", paused && "opacity-70")}>
            <span className="min-w-0 flex-1">
              <span className="flex items-baseline gap-2">
                <span className={cn("truncate text-sm font-medium", !a.named && "font-mono text-[13px]")}>{a.name}</span>
                <span className="shrink-0 text-xs text-muted-foreground">{a.space && `${a.space} · `}{a.project}</span>
              </span>
              {(ownLine || a.internal) && own.length > 0 && (
                <span className="mt-0.5 flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground">
                  {ownLine && <Hosts list={own} />}
                  {a.internal && (
                    <span>
                      {ownLine && "· "}
                      {blocked ? "Join this computer to open" : "on its network"}
                    </span>
                  )}
                </span>
              )}
              {also.length > 0 && (
                <span className="mt-0.5 flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground/80">
                  <span>also from</span>
                  <Hosts list={also} />
                </span>
              )}
              {off.length > 0 && (
                <span className="mt-0.5 flex flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground/60">
                  <span>paused at</span>
                  <Hosts list={off} plain />
                </span>
              )}
            </span>
            {paused ? (
              <span className="shrink-0 text-xs text-muted-foreground">Paused</span>
            ) : (
              <button onClick={() => app.Open(a.url)} disabled={blocked} title={blocked ? "Join this computer to open" : undefined} className="btn-small">
                Open <ArrowUpRight className="size-3" />
              </button>
            )}
          </li>
        )
      })}
    </ul>
  )
}

/** Addresses in a row, each opening on its own unless plain (a paused one opens nothing). */
function Hosts({ list, plain }: { list: { hostname: string; url: string }[]; plain?: boolean }) {
  return (
    <>
      {list.map((ad, i) => (
        <span key={ad.hostname} className="flex items-center gap-1.5">
          {i > 0 && <span aria-hidden>·</span>}
          {plain ? <span className="selectable font-mono text-[12px]">{ad.hostname}</span> : <AddressLink a={ad} />}
        </span>
      ))}
    </>
  )
}

/** Redirects whose destination the space did not say. */
function Redirects({ addresses }: { addresses: Address[] }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="mt-4">
      <button onClick={() => setOpen(!open)} aria-expanded={open}
        className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground hover:text-foreground">
        <ChevronRight className={cn("size-3.5 transition-transform", open && "rotate-90")} /> Redirects ({addresses.length})
      </button>
      {open && (
        <p className="mt-2 flex flex-wrap gap-x-1.5 px-1 text-xs text-muted-foreground">
          <Hosts list={addresses} />
        </p>
      )}
    </div>
  )
}

function PausedApps({ apps }: { apps: OpenApp[] }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="mt-4">
      <button onClick={() => setOpen(!open)} aria-expanded={open}
        className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground hover:text-foreground">
        <ChevronRight className={cn("size-3.5 transition-transform", open && "rotate-90")} /> Paused ({apps.length})
      </button>
      {open && <AppList apps={apps} notJoined={false} paused />}
    </div>
  )
}

// ── Home: every space at once ────────────────────────────────────────────────

/** What one space gave Home. */
interface SpaceSnapshot {
  apps: Apps
  databases: Database[]
  shares: Shares
  check: JoinCheck | null
}

/** One space on Home: what it last gave, whether it is being asked again, and why asking failed. */
interface Slot {
  data?: SpaceSnapshot
  loading: boolean
  error?: string
}

const refKey = (ref: SpaceRef) => ref.id ?? `${ref.account}/${ref.workspace}`

// Home shows what each space last gave at once, from this window's own
// storage, and replaces it as each space answers.
const cacheKey = (key: string) => `meshploy.home.${key}`
function recall(key: string): SpaceSnapshot | undefined {
  try {
    const raw = localStorage.getItem(cacheKey(key))
    return raw ? (JSON.parse(raw) as SpaceSnapshot) : undefined
  } catch {
    return undefined
  }
}
function remember(key: string, data: SpaceSnapshot) {
  try {
    localStorage.setItem(cacheKey(key), JSON.stringify(data))
  } catch {
    // A full or missing storage only costs the next open its head start.
  }
}

async function snapshot(t: Target): Promise<SpaceSnapshot> {
  const [apps, databases, shares, check] = await Promise.all([
    t.reach(),
    app.Databases(t.ref).catch(() => [] as Database[]),
    app.Shares(t.ref).catch(() => ({ from_here: [], with_me: [] }) as Shares),
    t.checkJoin().catch(() => null),
  ])
  return { apps, databases, shares, check }
}

function Home(props: {
  spaces: Space[]
  reach: Reach
  onError: (e: string) => void
  onSignIn: (s: Space) => void
  onPick: (s: Selection) => void
}) {
  const { spaces, reach } = props

  // The spaces Home can ask: those signed in directly, and those an account reaches now.
  const { targets, signedOut, unchecked, away, asking } = useMemo(() => {
    const targets: { key: string; target: Target; pick: Selection }[] = []
    const signedOut: Space[] = []
    const unchecked: Space[] = []
    const away: string[] = []
    let asking = false
    for (const s of spaces) {
      if (s.kind === "account") {
        if (!s.signed_in) {
          signedOut.push(s)
          continue
        }
        const ws = reach[s.id]
        if (ws === null || ws === undefined) asking = true
        if (!Array.isArray(ws)) continue
        for (const w of ws) {
          if (!w.id || !w.connected) {
            away.push(w.name)
            continue
          }
          const target = viaTarget(s, w)
          targets.push({ key: refKey(target.ref), target, pick: { t: "via", account: s.id, ws: w.id } })
        }
      } else if (unconfirmed(s)) {
        unchecked.push(s)
      } else if (s.signed_in) {
        const target = directTarget(s, () => {}, () => {})
        targets.push({ key: refKey(target.ref), target, pick: { t: "space", id: s.id } })
      } else {
        signedOut.push(s)
      }
    }
    return { targets, signedOut, unchecked, away, asking }
  }, [spaces, reach])

  const [slots, setSlots] = useState<Record<string, Slot>>({})
  const load = useCallback((key: string, target: Target) => {
    setSlots((all) => ({ ...all, [key]: { data: all[key]?.data ?? recall(key), loading: true } }))
    snapshot(target).then(
      (data) => {
        remember(key, data)
        setSlots((all) => ({ ...all, [key]: { data, loading: false } }))
      },
      (e) => setSlots((all) => ({ ...all, [key]: { data: all[key]?.data, loading: false, error: message(e) } })),
    )
  }, [])

  const keys = targets.map((t) => t.key).join(",")
  useEffect(() => {
    for (const { key, target } of targets) if (!slots[key]) load(key, target)
    // Each space is asked once when it first appears; Refresh asks them all again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [keys])
  const refresh = () => targets.forEach(({ key, target }) => load(key, target))

  const [query, setQuery] = useState("")
  const [joinMenu, setJoinMenu] = useState(false)

  const named = targets.map((t) => ({ ...t, slot: slots[t.key] }))
  const joined = named.find((t) => t.slot?.data?.check?.here)
  const knowsJoin = named.some((t) => t.slot?.data?.check)
  const busy = asking || named.some((t) => t.slot?.loading)
  const many = named.length > 1

  const apps: TaggedApp[] = []
  const databases: TaggedDatabase[] = []
  const fromHere: { sh: Share; t: (typeof named)[number] }[] = []
  const withMe: { sh: Share; t: (typeof named)[number] }[] = []
  for (const t of named) {
    const d = t.slot?.data
    if (!d) continue
    const away = d.check ? !d.check.here : false
    const space = many ? t.target.name : undefined
    for (const a of d.apps.open) apps.push({ ...a, space, spaceKey: t.key, away })
    for (const db of d.databases) databases.push({ ...db, space, spaceKey: t.key, away })
    for (const sh of d.shares.from_here) fromHere.push({ sh, t })
    for (const sh of d.shares.with_me) withMe.push({ sh, t })
  }
  // Apps this computer can open now come first; a private app in a space it has not joined waits below them.
  const blocked = (a: TaggedApp) => !!(a.internal && a.away)
  apps.sort((a, b) => Number(blocked(a)) - Number(blocked(b)) || a.name.localeCompare(b.name))
  databases.sort((a, b) => Number(!!a.away) - Number(!!b.away))
  withMe.sort((a, b) => Number(!!a.t.slot?.data?.check && !a.t.slot.data.check.here) - Number(!!b.t.slot?.data?.check && !b.t.slot.data.check.here))
  const q = query.trim().toLowerCase()
  const shown = q
    ? apps.filter((a) => [a.name, a.project, a.space ?? "", ...a.addresses.map((x) => x.hostname)].some((v) => v.toLowerCase().includes(q)))
    : apps
  const unreachable = named.filter((t) => t.slot?.error)
  const firstLoad = named.some((t) => !t.slot?.data && t.slot?.loading)

  return (
    <div className="px-8 pt-8 pb-10">
      <div className="flex items-center gap-2">
        <h1 className="text-xl font-semibold tracking-tight">Home</h1>
        <IconButton label="Ask every space again" onClick={refresh} disabled={busy}>
          <RefreshCw className={cn("size-3.5", busy && "animate-spin")} />
        </IconButton>
      </div>
      <p className="mt-1 text-sm text-muted-foreground">
        {named.length === 0
          ? "Sign in to a space to see what you can open."
          : `What you can open in ${named.length === 1 ? named[0].target.name : `your ${named.length} spaces`}.`}
      </p>

      {/* Which network this computer is on: at most one at a time. */}
      {joined ? (
        <p className="mt-5 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm">
          <Check className="size-4 text-ok" />
          <span>This computer is on <span className="font-medium">{joined.target.name}</span>'s network.</span>
          <button onClick={() => props.onPick(joined.pick)} className="text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
            Go to {joined.target.name}
          </button>
        </p>
      ) : knowsJoin ? (
        <div className="mt-5 flex flex-wrap items-center gap-x-3 gap-y-2 text-sm">
          <span className="flex items-center gap-2 text-muted-foreground">
            <Laptop className="size-4" /> This computer is not on any space's network, so private apps and sharing are off.
          </span>
          <span className="relative">
          <button onClick={() => (named.length === 1 ? props.onPick({ ...named[0].pick, join: true } as Selection) : setJoinMenu(true))} className="btn-ghost">
            Join{named.length === 1 ? ` ${named[0].target.name}` : " a space"}
          </button>
          {joinMenu && (
            <>
              <button aria-label="Close" className="fixed inset-0 z-10 cursor-default" onClick={() => setJoinMenu(false)} />
              <ul role="menu" className="absolute top-full right-0 z-20 mt-1 w-64 rounded-lg border border-border bg-popover p-1 shadow-xl">
                {named.map((t) => (
                  <li key={t.key}>
                    <button role="menuitem" onClick={() => { setJoinMenu(false); props.onPick({ ...t.pick, join: true } as Selection) }}
                      className="w-full rounded-md px-2.5 py-1.5 text-left text-sm hover:bg-accent">
                      <span className="block truncate">{t.target.name}</span>
                      <span className="block truncate font-mono text-[11px] text-muted-foreground">{t.target.address}</span>
                    </button>
                  </li>
                ))}
              </ul>
            </>
          )}
          </span>
        </div>
      ) : null}

      <section className="mt-8">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-medium">Running from this computer</h2>
          {joined && fromHere.length > 0 && (
            <button onClick={() => props.onPick(joined.pick)} className="btn-ghost"><Plus className="size-4" /> Share a port</button>
          )}
        </div>
        {fromHere.length > 0 ? (
          <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
            {fromHere.map(({ sh, t }) => (
              <FromHereRow key={`${t.key}/${sh.id}`} sh={sh} target={t.target} space={many ? t.target.name : undefined}
                onChanged={() => load(t.key, t.target)} onError={props.onError} />
            ))}
          </ul>
        ) : (
          <p className="mt-2 max-w-[64ch] text-sm text-muted-foreground">
            {joined
              ? <>Nothing shared. <button onClick={() => props.onPick(joined.pick)} className="underline underline-offset-4 hover:text-foreground">Share a port</button> in {joined.target.name} to let people open something running here.</>
              : "Nothing shared. Join a space to share what runs on this computer."}
          </p>
        )}
      </section>

      <section className="mt-8">
        <div className="flex items-center justify-between gap-4">
          <h2 className="text-sm font-medium">Open an app</h2>
          {apps.length > 10 && (
            <label className="flex w-60 items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1.5 focus-within:border-ring">
              <Search className="size-3.5 text-muted-foreground" />
              <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Find an app" aria-label="Find an app"
                className="min-w-0 flex-1 bg-transparent text-sm outline-none" />
            </label>
          )}
        </div>
        {apps.length === 0 ? (
          firstLoad ? <Loader2 className="mt-3 size-4 animate-spin text-muted-foreground" /> : (
            <p className="mt-2 text-sm text-muted-foreground">
              {named.length === 0 ? "None yet." : "None yet. Apps get an address in a space's console, under Routes."}
            </p>
          )
        ) : shown.length === 0 ? (
          <p className="mt-2 text-sm text-muted-foreground">No app matches “{query}”.</p>
        ) : (
          <AppList apps={shown} notJoined={false} />
        )}
      </section>

      {withMe.length > 0 && (
        <section className="mt-8">
          <h2 className="text-sm font-medium">Shared with you</h2>
          <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
            {withMe.map(({ sh, t }) => (
              <WithMeRow key={`${t.key}/${sh.id}`} sh={sh} away={t.slot?.data?.check?.here === false} space={many ? t.target.name : undefined} />
            ))}
          </ul>
        </section>
      )}

      {databases.length > 0 && (
        <section className="mt-8">
          <h2 className="text-sm font-medium">Databases</h2>
          <DatabaseList databases={databases} notJoined={false} />
        </section>
      )}

      {(unreachable.length > 0 || signedOut.length > 0 || unchecked.length > 0 || away.length > 0) && (
        <ul className="mt-10 space-y-1.5 border-t border-border pt-4 text-xs text-muted-foreground">
          {unchecked.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-x-2">
              <ShieldCheck className="size-3.5 text-warn" />
              <span>Compare {s.name}'s certificate fingerprint before the app uses it.</span>
              <button onClick={() => props.onPick({ t: "space", id: s.id })} className="underline-offset-4 hover:text-foreground hover:underline">Compare</button>
            </li>
          ))}
          {unreachable.map((t) => (
            <li key={t.key} className="flex flex-wrap items-center gap-x-2" title={t.slot?.error}>
              <TriangleAlert className="size-3.5 text-warn" />
              <span>
                Couldn't reach {t.target.name}.{t.slot?.data ? " Its apps are as it last listed them." : ""}
              </span>
              <button onClick={() => load(t.key, t.target)} className="underline-offset-4 hover:text-foreground hover:underline">Try again</button>
            </li>
          ))}
          {signedOut.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-x-2">
              <Lock className="size-3.5" />
              <span>Not signed in to {s.name}.</span>
              <button onClick={() => props.onSignIn(s)} className="underline-offset-4 hover:text-foreground hover:underline">Sign in</button>
            </li>
          ))}
          {away.map((name) => (
            <li key={name} className="flex items-center gap-x-2">
              <Router className="size-3.5" />
              <span>{name} is not connected to your account right now.</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

// ── An account ───────────────────────────────────────────────────────────────

function AccountDetail(props: {
  space: Space
  workspaces: Workspace[] | null | string | undefined
  onSignIn: () => void
  onReload: () => void
  onChanged: () => void
  onPick: (ws: string) => void
}) {
  const { space, workspaces: ws } = props
  return (
    <div className="px-8 pt-8 pb-10">
      <p className="text-xs text-muted-foreground">Account</p>
      <h1 className="mt-1 text-xl font-semibold tracking-tight">{space.name}</h1>
      <p className="selectable mt-1 text-[13px] text-muted-foreground">
        {space.email ? <>{space.email} · </> : null}
        <span className="font-mono">{hostOf(space.console_url)}</span>
      </p>

      <div className="mt-5 flex flex-wrap items-center gap-2">
        {space.signed_in ? (
          <span className="mr-2 flex items-center gap-1.5 text-sm text-ok"><Check className="size-4" /> Signed in</span>
        ) : (
          <button onClick={props.onSignIn} className="btn-primary">Sign in</button>
        )}
        <button onClick={() => app.Open(space.console_url)} className="btn-ghost">
          Open your account <ArrowUpRight className="size-3.5" />
        </button>
      </div>

      <section className="mt-8">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-medium">Spaces</h2>
          {space.signed_in && (
            <IconButton label="Ask again" onClick={props.onReload} disabled={ws === null}>
              <RefreshCw className={cn("size-3.5", ws === null && "animate-spin")} />
            </IconButton>
          )}
        </div>
        {!space.signed_in ? (
          <p className="mt-2 text-sm text-muted-foreground">Sign in to see them.</p>
        ) : ws === null || ws === undefined ? (
          <Loader2 className="mt-3 size-4 animate-spin text-muted-foreground" />
        ) : typeof ws === "string" ? (
          <p className="mt-2 text-sm text-destructive">{ws}</p>
        ) : ws.length === 0 ? (
          <p className="mt-2 max-w-[64ch] text-sm text-muted-foreground">
            None yet. A Cloud space appears here once it is running, and a server of your own once it is linked to your account.
          </p>
        ) : (
          <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
            {ws.map((w) => (
              <li key={w.id ?? w.server}>
                <button onClick={() => w.id && props.onPick(w.id)} disabled={!w.id}
                  className="flex w-full items-center gap-3 px-4 py-2.5 text-left hover:bg-accent/40 disabled:hover:bg-transparent">
                  <span className="grid size-8 shrink-0 place-items-center rounded-md bg-secondary text-muted-foreground">
                    {w.kind === "cloud" ? <Cloud className="size-4" /> : <Router className="size-4" />}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium">{w.name}</span>
                    <span className="block truncate text-xs text-muted-foreground">
                      {w.kind === "cloud" ? "Cloud" : "Your server"} · <span className="font-mono">{hostOf(w.console_url ?? w.server)}</span>
                      {!w.id && ` · ${unreachable(w)}`}
                      {w.id && !w.connected && " · not reachable right now"}
                    </span>
                  </span>
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>

      {space.signed_in && <SharedSpaces account={space} />}

      <div className="mt-10 flex gap-4 border-t border-border pt-4 text-sm">
        {space.signed_in && (
          <button onClick={async () => { await app.SignOut(space.id); props.onChanged() }} className="text-muted-foreground hover:text-foreground">
            Sign out
          </button>
        )}
        <button onClick={async () => { await app.Remove(space.id); props.onChanged() }} className="text-muted-foreground hover:text-destructive">
          Remove from this app
        </button>
      </div>
      {space.signed_in && (
        <p className="mt-3 max-w-[64ch] text-xs text-muted-foreground">
          Signing out forgets the sign-in on this computer. Your account lists this app under Agent apps until you disconnect it
          there. To add another account, sign out of this one in your browser first, then use + beside Accounts.
        </p>
      )}
    </div>
  )
}

/**
 * An account's spaces on shared servers, each joined from here. An account
 * plane too old to list them answers with an error, and the list stays away.
 */
function SharedSpaces({ account }: { account: Space }) {
  const [list, setList] = useState<AccountSpace[] | null>(null)
  useEffect(() => {
    app.AccountSpaces(account.id).then(setList, () => setList([]))
  }, [account.id])
  if (list === null || list.length === 0) return null
  return (
    <section className="mt-8">
      <h2 className="text-sm font-medium">On shared servers</h2>
      <ul className="mt-3 divide-y divide-border rounded-xl border border-border">
        {list.map((sp) => <SharedSpaceRow key={sp.id} account={account} space={sp} />)}
      </ul>
    </section>
  )
}

function SharedSpaceRow({ account, space }: { account: Space; space: AccountSpace }) {
  const [check, setCheck] = useState<JoinCheck | null>(null)
  const [joining, setJoining] = useState<"checking" | "ask" | "running" | null>(null)
  const [error, setError] = useState("")
  useEffect(() => {
    if (space.joinable) app.CheckJoinSpace(account.id, space.id).then(setCheck, () => setCheck(null))
  }, [account.id, space.id, space.joinable])

  const ask = async () => {
    setError("")
    setJoining("checking")
    try {
      setCheck(await app.CheckJoinSpace(account.id, space.id))
      setJoining("ask")
    } catch (e) {
      setJoining(null)
      setError(message(e))
    }
  }
  const join = async () => {
    setJoining("running")
    try {
      await app.JoinSpace(account.id, space.id)
      setCheck(await app.CheckJoinSpace(account.id, space.id))
      setJoining(null)
    } catch (e) {
      setJoining(null)
      setError(message(e))
    }
  }

  return (
    <li className="px-4 py-3">
      <div className="flex items-center gap-3">
        <span className="grid size-8 shrink-0 place-items-center rounded-md bg-secondary text-muted-foreground">
          <Cloud className="size-4" />
        </span>
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-medium">{space.name}</span>
          <span className="block truncate text-xs text-muted-foreground">
            <span className="font-mono">{space.address}</span>
            {!space.joinable && space.note && ` · ${space.note}`}
          </span>
        </span>
        {check?.here ? (
          <span className="flex items-center gap-1.5 text-xs text-ok"><Check className="size-3.5" /> This computer is on its network</span>
        ) : space.joinable && joining !== "ask" && joining !== "running" && (
          <button onClick={ask} disabled={joining !== null} className="btn-ghost">
            {joining === "checking" ? <Loader2 className="size-4 animate-spin" /> : <Laptop className="size-4" />} Join this computer
          </button>
        )}
      </div>
      {(joining === "ask" || joining === "running") && check && !check.here && (
        <div className={cn("mt-3 rounded-lg border bg-card p-3 text-sm", check.leaves ? "border-warn/50" : "border-border")}>
          {check.leaves && (
            <p className="mb-3 flex items-start gap-2 font-medium">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warn" />
              <span>
                This computer is on {check.leaves}. Joining {space.name} takes it off that network: its machines and apps stop
                answering from here until you join it again.
              </span>
            </p>
          )}
          <p>
            This computer joins {space.name}'s private network as a machine of yours, and counts toward the space's computers.
            {check.keeps && ` ${capitalise(check.keeps)} stays connected.`} Your system asks you to allow it.
          </p>
          <div className="mt-3 flex gap-2">
            <button onClick={join} disabled={joining === "running"} className="btn-primary">
              {joining === "running" ? <Loader2 className="size-4 animate-spin" /> : check.leaves ? "Leave it and join" : "Join"}
            </button>
            <button onClick={() => setJoining(null)} disabled={joining === "running"} className="btn-ghost">Cancel</button>
          </div>
        </div>
      )}
      {error && <p className="mt-2 text-sm text-destructive">{error}</p>}
    </li>
  )
}

/** A SHA-256 fingerprint in groups of four, four groups a line, as people compare it. */
function Fingerprint({ value }: { value: string }) {
  const groups = value.replace(/^sha256:/, "").match(/.{1,4}/g) ?? []
  return (
    <p className="selectable grid grid-cols-4 gap-x-3 gap-y-1 rounded-lg bg-secondary px-4 py-3 font-mono text-[13px] tracking-wide">
      {groups.map((g, i) => <span key={i}>{g}</span>)}
    </p>
  )
}

const COMPARE_HELP = "Compare it with the fingerprint this machine's installer printed, or the one its console shows under Domains. Anyone on a network can announce an install, so this is what tells the real one apart."

function CompareFingerprint(props: { name: string; host: string; fingerprint: string; onConfirm: () => Promise<void>; onCancel: () => void }) {
  const [busy, setBusy] = useState(false)
  return (
    <Dialog title={`Is this ${props.name}?`} onClose={props.onCancel}>
      <p className="mt-1 font-mono text-xs text-muted-foreground">{props.host}</p>
      <p className="mt-4 text-sm text-muted-foreground">{COMPARE_HELP}</p>
      <div className="mt-4"><Fingerprint value={props.fingerprint} /></div>
      <div className="mt-6 flex justify-end gap-2">
        <button onClick={props.onCancel} className="btn-ghost">They differ</button>
        <button disabled={busy} onClick={async () => { setBusy(true); await props.onConfirm(); setBusy(false) }} className="btn-primary">
          {busy ? <Loader2 className="size-4 animate-spin" /> : <Check className="size-4" />} It matches
        </button>
      </div>
    </Dialog>
  )
}

/** On a space kept before its authority was compared: the comparison, before anything else. */
function CheckAuthority({ target, onError }: { target: Target; onError: (e: string) => void }) {
  const [busy, setBusy] = useState(false)
  return (
    <section className="mt-5 max-w-[34rem] rounded-xl border border-warn/40 p-4">
      <h2 className="flex items-center gap-2 text-sm font-medium"><ShieldCheck className="size-4 text-warn" /> Compare its certificate fingerprint</h2>
      <p className="mt-2 text-sm text-muted-foreground">
        The app signs in to {target.name} and joins its network only once you have checked this. {COMPARE_HELP}
      </p>
      <div className="mt-4"><Fingerprint value={target.caFingerprint ?? ""} /></div>
      <div className="mt-4 flex flex-wrap gap-2">
        <button disabled={busy} className="btn-primary" onClick={async () => {
          setBusy(true)
          try { await target.confirm?.() } catch (e) { onError(message(e)) }
          setBusy(false)
        }}>
          {busy ? <Loader2 className="size-4 animate-spin" /> : <Check className="size-4" />} It matches
        </button>
        {target.remove && <button onClick={target.remove} className="btn-ghost">They differ, remove it</button>}
      </div>
    </section>
  )
}

function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: React.ReactNode }) {
  return (
    <div className="fixed inset-0 z-10 grid place-items-center bg-black/50 p-6" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div role="dialog" aria-label={title} className="w-full max-w-md rounded-xl border border-border bg-popover p-6 shadow-2xl">
        <div className="flex items-start justify-between gap-4">
          <h2 className="font-semibold">{title}</h2>
          <button onClick={onClose} aria-label="Close" className="text-muted-foreground hover:text-foreground"><X className="size-4" /></button>
        </div>
        {children}
      </div>
    </div>
  )
}

function AddByAddress({ onClose, onAdded }: { onClose: () => void; onAdded: (s: Space) => void }) {
  const [address, setAddress] = useState("")
  const [fingerprint, setFingerprint] = useState("")
  // asking is a local install, whose certificate this computer cannot check
  // without the fingerprint its installer printed.
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError("")
    try {
      onAdded(await app.AddByAddress(address, asking ? fingerprint : ""))
    } catch (err) {
      const m = message(err)
      if (m.startsWith("needs-fingerprint")) setAsking(true)
      else setError(m)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog title="Add a space by its address" onClose={onClose}>
      <form onSubmit={submit} className="mt-4">
        <label htmlFor="address" className="text-sm text-muted-foreground">Its console's address</label>
        <input id="address" autoFocus value={address} onChange={(e) => { setAddress(e.target.value); setAsking(false) }} placeholder="console.example.com"
          className="mt-1.5 w-full rounded-lg border border-border bg-background px-3 py-2 font-mono text-sm outline-none focus:border-ring" />
        {asking ? (
          <>
            <p className="mt-4 text-sm text-muted-foreground">
              This Meshploy has no domain and signs its own certificates. Paste the fingerprint its installer printed, also shown on its domain's page in the console.
            </p>
            <input id="fingerprint" autoFocus value={fingerprint} onChange={(e) => setFingerprint(e.target.value)} placeholder="sha256:…"
              aria-label="Certificate fingerprint"
              className="mt-2 w-full rounded-lg border border-border bg-background px-3 py-2 font-mono text-xs outline-none focus:border-ring" />
          </>
        ) : (
          <p className="mt-3 text-xs text-muted-foreground">
            A Meshploy with no domain asks for its certificate fingerprint next.
          </p>
        )}
        {error && <p role="alert" className="mt-2 text-sm text-destructive">{error}</p>}
        <div className="mt-5 flex justify-end gap-2">
          <button type="button" onClick={onClose} className="btn-ghost">Cancel</button>
          <button type="submit" disabled={busy || !address.trim() || (asking && !fingerprint.trim())} className="btn-primary">
            {busy ? <Loader2 className="size-4 animate-spin" /> : "Add"}
          </button>
        </div>
      </form>
    </Dialog>
  )
}

function SigningIn({ space, started, onCancel }: { space: Space; started: SignInStarted; onCancel: () => void }) {
  return (
    <Dialog title={`Sign in to ${space.name}`} onClose={onCancel}>
      {started.user_code ? (
        <>
          <p className="mt-3 text-sm text-muted-foreground">Approve it in your browser, which just opened. Check it shows this code.</p>
          <p className="selectable mt-4 rounded-lg bg-secondary py-3 text-center font-mono text-2xl tracking-[0.2em]">{started.user_code}</p>
        </>
      ) : (
        <p className="mt-3 text-sm text-muted-foreground">
          Approve it in your browser, which just opened. The page names this app, the Meshploy app on this computer.
        </p>
      )}
      <p className="mt-4 flex items-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="size-4 animate-spin" /> Waiting for approval…
      </p>
      <button onClick={() => app.Open(started.verification_url)} className="mt-4 text-sm text-muted-foreground underline-offset-4 hover:text-foreground hover:underline">
        Open the page again
      </button>
    </Dialog>
  )
}
