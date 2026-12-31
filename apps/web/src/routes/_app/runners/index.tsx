import { createFileRoute, Link, useNavigate, useSearch } from "@tanstack/react-router"
import { useEffect, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { AlertTriangle, Check, Copy, ExternalLink, Loader2, Play, Plus, ServerCrash, Timer, Workflow } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { MetricTile } from "@/components/layout/resource-workbench"
import { MachinePicker } from "@/components/runners/machine-picker"
import { OptionSelect } from "@/components/layout/option-select"
import { SizePicker } from "@/components/runners/size-picker"
import { HelpButton } from "@/help/help-button"
import { allowedMachines, ApiError, placementText, poolState, runners, startCreateApp, startInstall, type RunnerSizeName, runsOnSnippet, type RunnerPool, type RunnersApp } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useIsAdmin, useOrgStore } from "@/store/org-store"
import { useFeatures } from "@/lib/use-features"
import { useNodeLabel } from "@/components/nodes/use-node-label"

export const Route = createFileRoute("/_app/runners/")({
  component: RunnersPage,
})

function RunnersPage() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [creating, setCreating] = useState(false)
  const features = useFeatures()

  // GitHub sends the browser back here once the runners App is made or installed.
  const search = useSearch({ strict: false }) as Record<string, string>
  useEffect(() => {
    if (search.github_setup || search.github) {
      qc.invalidateQueries({ queryKey: ["runner-apps", orgId] })
      navigate({ to: "/runners", replace: true })
    }
  }, [search.github_setup, search.github, orgId, qc, navigate])

  const apps = useQuery({ queryKey: ["runner-apps", orgId], queryFn: () => runners.apps(orgId!, token), enabled: !!orgId })
  const pools = useQuery({ queryKey: ["runner-pools", orgId], queryFn: () => runners.pools(orgId!, token), enabled: !!orgId, refetchInterval: 10_000 })

  if (features.loading || apps.isLoading || pools.isLoading) {
    return <div className="flex items-center justify-center h-64 gap-2 text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" /><span className="text-sm">Loading runners…</span></div>
  }
  if (apps.isError || pools.isError) {
    return (
      <div className="flex flex-col items-center justify-center h-64 gap-3 text-muted-foreground">
        <ServerCrash className="h-8 w-8 text-destructive/60" />
        <p className="text-sm">Failed to load runners</p>
      </div>
    )
  }

  if (!features.runners) return <RunnersOff isAdmin={isAdmin} />

  const connected = (apps.data ?? []).filter(a => a.connected)
  const pending = (apps.data ?? []).filter(a => !a.connected)
  const installed = connected[0]
  const list = pools.data ?? []
  const running = list.reduce((n, p) => n + p.running, 0)
  const waiting = list.reduce((n, p) => n + Math.max(0, p.assigned - p.running), 0)

  return (
    <div className="console-page p-6 space-y-6">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight flex items-center gap-2"><span>Runners</span><HelpButton topic="runners" label="How runners work" /></h1>
          <p className="text-sm text-muted-foreground mt-0.5 max-w-2xl">
            GitHub Actions jobs run on this workspace's machines. Each job gets a fresh runner that is removed when it finishes.
          </p>
        </div>
        {installed && isAdmin && <Button onClick={() => setCreating(true)}><Plus className="size-4" />New pool</Button>}
      </div>

      {!installed && <SetupCard pending={pending[0]} isAdmin={isAdmin} orgId={orgId!} token={token} />}

      {installed && (
        <>
          <Connections connected={connected} pending={pending} isAdmin={isAdmin} orgId={orgId!} token={token} />
          <div className="resource-metrics">
            <MetricTile icon={Workflow} label="Pools" value={list.length} detail={connected.length === 1 ? `For ${installed.name} on GitHub` : `For ${connected.length} GitHub organisations`} />
            <MetricTile icon={Play} label="Running now" value={running} unit={running === 1 ? "job" : "jobs"} detail="Across every pool" />
            <MetricTile icon={Timer} label="Waiting" value={waiting} unit={waiting === 1 ? "job" : "jobs"} detail="Assigned by GitHub, not started yet" />
          </div>
          <PoolsTable pools={list} onCreate={isAdmin ? () => setCreating(true) : undefined} />
        </>
      )}

      {installed && <NewPoolDialog open={creating} onOpenChange={setCreating} apps={connected} orgId={orgId!} token={token} />}
    </div>
  )
}

function RunnersOff({ isAdmin }: { isAdmin: boolean }) {
  return (
    <div className="console-page p-6 space-y-6">
      <h1 className="text-xl font-semibold tracking-tight">Runners</h1>
      <div className="rounded-lg border border-dashed border-border/60 py-14 px-6 flex flex-col items-center gap-4 text-center">
        <Workflow className="h-8 w-8 text-muted-foreground/30" />
        <p className="text-sm text-muted-foreground">CI runners are off in this workspace. {isAdmin ? "Turn them on under Features." : "An owner or admin can turn them on."}</p>
        {isAdmin && <Button variant="outline" render={<Link to="/features" />}>Open Features</Button>}
      </div>
    </div>
  )
}

function SetupCard({ pending, isAdmin, orgId, token }: { pending?: RunnersApp; isAdmin: boolean; orgId: string; token: string }) {
  const [githubOrg, setGithubOrg] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  async function create() {
    setBusy(true); setError("")
    try {
      await startCreateApp(orgId, githubOrg, token)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Could not start the GitHub App")
      setBusy(false)
    }
  }

  async function install() {
    if (!pending) return
    setBusy(true); setError("")
    try {
      await startInstall(orgId, pending, token)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : "Could not get the install link")
      setBusy(false)
    }
  }

  const steps = ["Create the App", "Install it", "Make a pool"]
  return (
    <div className="rounded-lg border border-dashed border-border/60 py-14 px-6 flex flex-col items-center gap-5 text-center">
      <Workflow className="h-8 w-8 text-muted-foreground/30" />
      <div className="space-y-1 max-w-lg">
        <p className="text-sm text-muted-foreground">Run your CI on your own machines</p>
        <p className="text-xs text-muted-foreground/60">
          A GitHub App registers runners for your organisation. It manages self-hosted runners and nothing else, and cannot read your code.
        </p>
      </div>
      <ol className="flex flex-wrap items-center justify-center gap-x-5 gap-y-2 text-xs text-muted-foreground">
        {steps.map((step, i) => {
          const done = !!pending && i === 0
          return (
            <li key={step} className={`flex items-center gap-2 ${done ? "text-muted-foreground/50" : ""}`}>
              <span className="grid size-5 place-items-center rounded-full border border-border text-[11px]">{done ? <Check className="size-3" /> : i + 1}</span>
              {step}
            </li>
          )
        })}
      </ol>
      {!isAdmin && <p className="text-xs text-muted-foreground/60">An owner or admin of this workspace turns runners on.</p>}
      {isAdmin && !pending && (
        <div className="flex flex-wrap items-center justify-center gap-2">
          <Input aria-label="GitHub organisation" value={githubOrg} onChange={e => setGithubOrg(e.target.value)} placeholder="GitHub organisation" className="h-9 w-56" />
          <Button size="sm" onClick={create} disabled={busy || !githubOrg.trim()} className="h-9">{busy ? <Loader2 className="size-3.5 animate-spin" /> : <ExternalLink className="size-3.5" />}Create the App on GitHub</Button>
        </div>
      )}
      {isAdmin && pending && (
        <Button size="sm" onClick={install} disabled={busy} className="h-9">{busy ? <Loader2 className="size-3.5 animate-spin" /> : <ExternalLink className="size-3.5" />}Install {pending.gh_app_slug || "the App"} on GitHub</Button>
      )}
      {error && <p className="text-xs text-destructive">{error}</p>}
    </div>
  )
}

/** The GitHub organisations runners are connected to, and a way to connect another. */
function Connections({ connected, pending, isAdmin, orgId, token }: { connected: RunnersApp[]; pending: RunnersApp[]; isAdmin: boolean; orgId: string; token: string }) {
  const [busy, setBusy] = useState("")
  const [error, setError] = useState("")
  async function run(key: string, fn: () => Promise<void>) {
    setBusy(key); setError("")
    try { await fn() } catch (e) { setError(e instanceof ApiError ? e.message : "GitHub could not be reached"); setBusy("") }
  }
  return (
    <div className="flex flex-wrap items-center gap-2 text-sm">
      <span className="text-xs text-muted-foreground mr-1">Connected to</span>
      {connected.map(a => (
        <span key={a.id} className="inline-flex items-center gap-1.5 rounded-lg border border-border px-2.5 py-1">
          <span className="size-1.5 rounded-full bg-emerald-500" aria-hidden />{a.name}
        </span>
      ))}
      {pending.map(a => (
        <span key={a.id} className="inline-flex items-center gap-2 rounded-lg border border-dashed border-border px-2.5 py-1 text-muted-foreground">
          {a.gh_app_slug || a.name}
          {isAdmin && (
            <button type="button" className="text-xs text-primary hover:underline disabled:opacity-50" disabled={!!busy} onClick={() => run(a.id, () => startInstall(orgId, a, token))}>
              {busy === a.id ? "Opening…" : "Install"}
            </button>
          )}
        </span>
      ))}
      {isAdmin && <Button variant="ghost" size="sm" render={<Link to="/integrations/new" search={{ category: "runners" }} />}><Plus className="size-3.5" />Connect an organisation</Button>}
      {isAdmin && <Link to="/integrations/runners" className="text-xs text-muted-foreground hover:text-foreground hover:underline">Manage in Integrations</Link>}
      {error && <span className="text-xs text-destructive">{error}</span>}
    </div>
  )
}

function PoolsTable({ pools, onCreate }: { pools: RunnerPool[]; onCreate?: () => void }) {
  const navigate = useNavigate()
  const nodeLabel = useNodeLabel()
  if (pools.length === 0) {
    return (
      <div className="rounded-lg border border-dashed border-border/60 py-14 flex flex-col items-center gap-3">
        <Workflow className="h-8 w-8 text-muted-foreground/30" />
        <div className="text-center">
          <p className="text-sm text-muted-foreground">No pools yet</p>
          <p className="text-xs text-muted-foreground/60 mt-0.5">A pool keeps runners for your workflows, which ask for it by name with runs-on</p>
        </div>
        {onCreate && <Button size="sm" onClick={onCreate} className="mt-1"><Plus className="h-3.5 w-3.5 mr-1" />New pool</Button>}
      </div>
    )
  }
  const open = (p: RunnerPool) => navigate({ to: "/runners/$poolId", params: { poolId: p.id } })
  return (
    <div className="console-data-table quiet-surface rounded-xl border border-border overflow-hidden">
      <Table>
        <TableHeader>
          <TableRow className="hover:bg-transparent border-border/60">
            <TableHead className="text-xs font-medium text-muted-foreground">Pool</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">For</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Running</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Waiting</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Machines</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">State</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {pools.map(p => {
            const state = poolState(p)
            return (
              <TableRow key={p.id} tabIndex={0} aria-label={`Open pool ${p.name}`}
                className="cursor-pointer hover:bg-muted/30 border-border/40 transition-colors"
                onClick={() => open(p)} onKeyDown={e => { if (e.key === "Enter") open(p) }}>
                <TableCell className="py-3.5">
                  <Link to="/runners/$poolId" params={{ poolId: p.id }} className="font-medium hover:underline">{p.name}</Link>
                  <div className="font-mono text-xs text-muted-foreground">runs-on: {p.name}</div>
                </TableCell>
                <TableCell className="text-sm">{p.repo ? `${p.owner}/${p.repo}` : p.owner}</TableCell>
                <TableCell className="text-sm">
                  <div className="tabular-nums">{p.running} of {p.max_concurrent}</div>
                  <div className="text-xs text-muted-foreground capitalize">{p.size}{p.capacity < p.max_concurrent ? `, room for ${p.capacity}` : ""}</div>
                </TableCell>
                <TableCell className="text-sm tabular-nums">{Math.max(0, p.assigned - p.running)}</TableCell>
                <TableCell className="text-sm">
                  <div>{allowedMachines(p, nodeLabel)}</div>
                  {placementText(p, nodeLabel) && <div className="text-xs text-muted-foreground">{placementText(p, nodeLabel)}</div>}
                </TableCell>
                <TableCell>
                  {state.warn
                    ? <Badge variant="destructive" className="gap-1"><AlertTriangle className="size-3" />{state.text}</Badge>
                    : <Badge variant="secondary">{state.text}</Badge>}
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </div>
  )
}

function NewPoolDialog({ open, onOpenChange, apps, orgId, token }: { open: boolean; onOpenChange: (v: boolean) => void; apps: RunnersApp[]; orgId: string; token: string }) {
  const [appId, setAppId] = useState(apps[0]?.id ?? "")
  const app = apps.find(a => a.id === appId) ?? apps[0]
  const qc = useQueryClient()
  const [name, setName] = useState("ci")
  const [repo, setRepo] = useState("")
  const [max, setMax] = useState("2")
  const [machines, setMachines] = useState<string[]>([])
  const [size, setSize] = useState<RunnerSizeName>("standard")
  const [sandboxed, setSandboxed] = useState(false)
  const [made, setMade] = useState<RunnerPool | null>(null)
  const [copied, setCopied] = useState(false)

  const create = useMutation({
    mutationFn: () => runners.createPool(orgId, {
      name: name.trim(), git_integration_id: app.id, repo: repo.trim() || undefined,
      max_concurrent: Number(max) || 2, nodes: machines, sandboxed, size,
    }, token),
    onSuccess: pool => { setMade(pool); qc.invalidateQueries({ queryKey: ["runner-pools", orgId] }) },
  })

  function close(v: boolean) {
    onOpenChange(v)
    if (!v) { setMade(null); create.reset(); setCopied(false) }
  }

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="sm:max-w-lg">
        {!made ? (
          <>
            <DialogHeader>
              <DialogTitle>New pool</DialogTitle>
              <DialogDescription>Runners for {app.name}, started when GitHub has jobs for this pool and removed after each one.</DialogDescription>
            </DialogHeader>
            <div className="space-y-5 py-1">
              {apps.length > 1 && (
                <div className="flex flex-col gap-2 text-sm">
                  <span className="font-medium">From</span>
                  <OptionSelect label="GitHub organisation" value={app.id} onChange={setAppId} options={apps.map(a => ({ value: a.id, label: a.name }))} className="w-full" />
                </div>
              )}
              <label className="flex flex-col gap-2 text-sm">
                <span className="font-medium">Name</span>
                <Input value={name} onChange={e => setName(e.target.value.toLowerCase())} className="h-10 font-mono" />
                <span className="text-xs text-muted-foreground">Workflows ask for it with runs-on. Lowercase letters, digits and hyphens.</span>
              </label>
              <label className="flex flex-col gap-2 text-sm">
                <span className="font-medium">Repository <span className="text-muted-foreground font-normal">(optional)</span></span>
                <Input value={repo} onChange={e => setRepo(e.target.value)} placeholder={`Every repository of ${app.name}`} className="h-10" />
              </label>
              <label className="flex flex-col gap-2 text-sm">
                <span className="font-medium">Most at once</span>
                <Input type="number" min={1} max={50} value={max} onChange={e => setMax(e.target.value)} className="h-10 w-32" />
              </label>
              <div className="flex flex-col gap-2 text-sm">
                <span className="font-medium">Runner size</span>
                <SizePicker value={size} onChange={setSize} />
              </div>
              <div className="flex flex-col gap-2 text-sm">
                <span className="font-medium">Machines</span>
                {open && <MachinePicker orgId={orgId} token={token} value={machines} onChange={setMachines} />}
              </div>
              <label className="flex items-center justify-between gap-3 text-sm">
                <span>
                  <span className="font-medium">Sandboxed</span>
                  <span className="block text-xs text-muted-foreground">Each runner gets its own kernel. Safer for code you do not fully trust, a little slower.</span>
                </span>
                <Switch checked={sandboxed} onCheckedChange={setSandboxed} />
              </label>
              {create.error && <p className="text-sm text-destructive">{create.error instanceof ApiError ? create.error.message : "Could not make the pool"}</p>}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => close(false)}>Cancel</Button>
              <Button onClick={() => create.mutate()} disabled={!name.trim() || create.isPending}>{create.isPending && <Loader2 className="size-4 animate-spin" />}Make the pool</Button>
            </DialogFooter>
          </>
        ) : (
          <>
            <DialogHeader>
              <DialogTitle>{made.name} is ready</DialogTitle>
              <DialogDescription>GitHub learns of it within a few seconds. Point a workflow at it.</DialogDescription>
            </DialogHeader>
            <pre className="dark rounded-lg bg-background p-4 font-mono text-sm text-foreground">{runsOnSnippet(made)}</pre>
            <DialogFooter>
              <Button variant="outline" onClick={() => { navigator.clipboard.writeText(runsOnSnippet(made)); setCopied(true) }}>
                {copied ? <Check className="size-4" /> : <Copy className="size-4" />}{copied ? "Copied" : "Copy"}
              </Button>
              <Button render={<Link to="/runners/$poolId" params={{ poolId: made.id }} />} onClick={() => close(false)}>Open the pool</Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
