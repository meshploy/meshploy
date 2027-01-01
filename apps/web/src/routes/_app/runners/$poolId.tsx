import { createFileRoute, Link, useNavigate } from "@tanstack/react-router"
import { useEffect, useMemo, useState } from "react"
import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { AlertTriangle, CircleDashed, LoaderCircle, Pause, ArrowLeft, Check, CheckCircle2, Circle, CircleSlash, Clock, Copy, ExternalLink, Settings2, Loader2, Play, ServerCrash, Timer, Trash2, XCircle } from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { MetricTile } from "@/components/layout/resource-workbench"
import { OptionSelect } from "@/components/layout/option-select"
import { MachinePicker } from "@/components/runners/machine-picker"
import { SizePicker } from "@/components/runners/size-picker"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { allowedMachines, ApiError, formatDuration, poolState, runners, sizeText, type RunnerSizeName, runsOnSnippet, secondsBetween, type RunnerJob, type RunnerPool, type RunnerPoolSummary } from "@/lib/api"
import { formatRelativeTime } from "@/lib/utils"
import { useAuthStore } from "@/store/auth-store"
import { useIsAdmin, useOrgStore } from "@/store/org-store"
import { useNodeLabel } from "@/components/nodes/use-node-label"

export const Route = createFileRoute("/_app/runners/$poolId")({
  component: PoolPage,
})

const runURL = (j: RunnerJob) => `https://github.com/${j.owner}/${j.repo}/actions/runs/${j.workflow_run_id}`

/** Why the pool's waiting jobs do not run, in one sentence, or nothing when they do. */
function whyNothingRuns(p: RunnerPool): { title: string; detail: string } | null {
  const waiting = Math.max(0, p.assigned - p.running)
  if (!p.enabled) return { title: "Paused", detail: "No runners start while the pool is paused. GitHub keeps its jobs waiting until you resume it." }
  if (p.last_error) return { title: "Runners cannot start", detail: p.last_error }
  if (!p.listening) return { title: "Connecting to GitHub", detail: "The pool's listener is opening its session with GitHub. Jobs are picked up as soon as it holds it." }
  if (waiting === 0) return null
  if (p.runners >= p.max_concurrent) {
    return { title: `${waiting} ${waiting === 1 ? "job waits" : "jobs wait"}. The pool is at its maximum`, detail: `All ${p.max_concurrent} runners are busy. Raise the pool's maximum, or choose more machines.` }
  }
  return null
}


function PoolPage() {
  const { poolId } = Route.useParams()
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [copied, setCopied] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [editing, setEditing] = useState(false)
  const nodeLabel = useNodeLabel()

  const pool = useQuery({ queryKey: ["runner-pool", orgId, poolId], queryFn: () => runners.pool(orgId!, poolId, token), enabled: !!orgId, refetchInterval: 5_000 })
  const openJobs = useQuery({ queryKey: ["runner-open", orgId, poolId], queryFn: () => runners.jobs(orgId!, poolId, token, { state: "open" }), enabled: !!orgId, refetchInterval: 5_000 })
  const summary = useQuery({ queryKey: ["runner-summary", orgId, poolId], queryFn: () => runners.summary(orgId!, poolId, token), enabled: !!orgId, refetchInterval: 15_000 })

  const pause = useMutation({
    mutationFn: (enabled: boolean) => runners.updatePool(orgId!, poolId, { enabled }, token),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["runner-pool", orgId, poolId] }); qc.invalidateQueries({ queryKey: ["runner-pools", orgId] }) },
  })
  const remove = useMutation({
    mutationFn: () => runners.deletePool(orgId!, poolId, token),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["runner-pools", orgId] }); navigate({ to: "/runners" }) },
  })

  if (pool.isLoading) {
    return <div className="flex items-center justify-center h-64 gap-2 text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" /><span className="text-sm">Loading pool…</span></div>
  }
  if (pool.isError || !pool.data) {
    return (
      <div className="flex flex-col items-center justify-center h-64 gap-3 text-muted-foreground">
        <ServerCrash className="h-8 w-8 text-destructive/60" />
        <p className="text-sm">This pool could not be loaded</p>
        <Link to="/runners" className="text-sm text-primary hover:underline">Back to runners</Link>
      </div>
    )
  }

  const p = pool.data
  const state = poolState(p)
  const why = whyNothingRuns(p)
  const open = openJobs.data?.jobs ?? []

  return (
    <div className="console-page p-6 space-y-6">
      <div className="space-y-3">
        <Link to="/runners" className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"><ArrowLeft className="size-3" />Runners</Link>
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <h1 className="text-xl font-semibold tracking-tight flex items-center gap-3">
              {p.name}
              {state.warn ? <Badge variant="destructive" className="gap-1"><AlertTriangle className="size-3" />{state.text}</Badge> : <Badge variant="secondary">{state.text}</Badge>}
            </h1>
            <p className="text-sm text-muted-foreground mt-0.5">
              For {p.repo ? `${p.owner}/${p.repo}` : `every repository of ${p.owner}`}. Up to {p.max_concurrent} at once, each runner {sizeText(p.size).toLowerCase()}{p.sandboxed ? ", sandboxed" : ""}.
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" title={runsOnSnippet(p)} onClick={() => { navigator.clipboard.writeText(runsOnSnippet(p)); setCopied(true); setTimeout(() => setCopied(false), 1500) }}>
              {copied ? <Check className="size-4" /> : <Copy className="size-4" />}{copied ? "Copied" : "Copy workflow snippet"}
            </Button>
            {isAdmin && (
              <Button variant="outline" onClick={() => pause.mutate(!p.enabled)} disabled={pause.isPending}>
                {pause.isPending ? <Loader2 className="size-4 animate-spin" /> : p.enabled ? <Pause className="size-4" /> : <Play className="size-4" />}
                {p.enabled ? "Pause" : "Resume"}
              </Button>
            )}
            {isAdmin && <Button variant="outline" onClick={() => setEditing(true)}><Settings2 className="size-4" />Edit</Button>}
            {isAdmin && <Button variant="outline" onClick={() => setConfirmDelete(true)}><Trash2 className="size-4" />Remove</Button>}
          </div>
        </div>
      </div>

      {why && (
        <div className={`rounded-xl border p-4 ${!p.enabled ? "border-border bg-muted/20" : p.last_error ? "border-destructive/40 bg-destructive/5" : "border-amber-500/40 bg-amber-500/5"}`}>
          <p className="text-sm font-medium flex items-center gap-2">{p.enabled ? <AlertTriangle className={`size-4 ${p.last_error ? "text-destructive" : "text-amber-500"}`} /> : <Pause className="size-4 text-muted-foreground" />}{why.title}</p>
          <p className="mt-1 text-sm text-muted-foreground break-words">{why.detail}</p>
          {p.last_error_at && <p className="mt-1 text-xs text-muted-foreground/70">{formatRelativeTime(new Date(p.last_error_at))}</p>}
        </div>
      )}

      <LastDay summary={summary.data} pool={p} />

      <Machines pool={p} byNode={summary.data?.by_node ?? {}} />

      <section className="space-y-3">
        <h2 className="text-sm font-semibold">Now</h2>
        {open.length === 0
          ? <p className="text-sm text-muted-foreground">No jobs running or waiting. GitHub gives this pool a job when a workflow asks for runs-on {p.name}.</p>
          : (
            <div className="quiet-surface rounded-xl border border-border divide-y divide-border/50">
              {open.map(j => (
                <div key={j.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-3 text-sm">
                  {j.started_at || j.runner_state === "running"
                    ? <LoaderCircle className="size-4 text-amber-500 motion-safe:animate-[spin_2s_linear_infinite]" aria-label="Running" />
                    : <CircleDashed className="size-4 text-muted-foreground" aria-label="Waiting" />}
                  <span className="font-medium">{j.job_name}</span>
                  <span className="text-muted-foreground">{j.owner}/{j.repo} #{j.workflow_run_id}</span>
                  <span className="text-muted-foreground">{openJobText(j, p, nodeLabel)}</span>
                  <Elapsed since={j.started_at ?? j.queued_at} className="ml-auto tabular-nums text-muted-foreground" />
                  <a href={runURL(j)} target="_blank" rel="noreferrer" className="text-muted-foreground hover:text-foreground" aria-label="Open on GitHub"><ExternalLink className="size-4" /></a>
                </div>
              ))}
            </div>
          )}
      </section>

      <JobHistory orgId={orgId!} poolId={poolId} token={token} summary={summary.data} />

      {isAdmin && <EditPoolDialog open={editing} onOpenChange={setEditing} pool={p} orgId={orgId!} token={token} />}

      <Dialog open={confirmDelete} onOpenChange={o => { if (!remove.isPending) setConfirmDelete(o) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove {p.name}?</DialogTitle>
            <DialogDescription>
              Its runners stop, GitHub forgets the pool, and its job history is deleted. Workflows that ask for runs-on {p.name} then wait until another pool takes that name.
            </DialogDescription>
          </DialogHeader>
          {remove.error && <p className="text-sm text-destructive">{remove.error instanceof ApiError ? remove.error.message : "Could not remove the pool"}</p>}
          <DialogFooter>
            <Button variant="outline" onClick={() => setConfirmDelete(false)} disabled={remove.isPending}>Keep it</Button>
            <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>{remove.isPending && <Loader2 className="size-4 animate-spin" />}Remove the pool</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}

/** The last 24 hours: how many jobs, how long they waited and ran, and the runner minutes kept off GitHub's hosted runners. */
function LastDay({ summary, pool }: { summary?: RunnerPoolSummary; pool: RunnerPool }) {
  const failed = summary?.failed ?? 0
  return (
    <div className="resource-metrics">
      <MetricTile icon={CheckCircle2} label="Jobs, last 24 hours" value={summary?.jobs ?? "…"} detail={failed ? `${failed} failed` : "None failed"} />
      <MetricTile icon={Timer} label="Median wait" value={formatDuration(summary?.median_wait) || "None yet"} detail="From queued to running" />
      <MetricTile icon={Play} label="Median run" value={formatDuration(summary?.median_run) || "None yet"} detail={`${pool.running} of ${pool.max_concurrent} runners busy now`} />
      <MetricTile icon={Clock} label="Runner minutes on your machines" value={summary?.run_minutes ?? "…"} unit="min" detail="Minutes not run on GitHub's hosted runners" />
    </div>
  )
}

const resultIcon: Record<string, typeof CheckCircle2> = { succeeded: CheckCircle2, failed: XCircle, canceled: CircleSlash }

function ResultMark({ result }: { result: string }) {
  const Icon = resultIcon[result] ?? Circle
  const tone = result === "succeeded" ? "text-emerald-500" : result === "failed" ? "text-destructive" : "text-muted-foreground"
  return <span className={`inline-flex items-center gap-1.5 ${tone}`}><Icon className="size-4" /><span className="text-xs capitalize text-muted-foreground">{result}</span></span>
}

/** The history's page size: about the last ten pushes of a busy repository. */
const PAGE = 50

/**
 * Finished jobs, newest first, 50 at a time with Load more. Filters search the
 * whole history on the server. Every 5 seconds only jobs finished since the
 * newest one shown are fetched, and added on top.
 */
function JobHistory({ orgId, poolId, token, summary }: { orgId: string; poolId: string; token: string; summary?: RunnerPoolSummary }) {
  const [repo, setRepo] = useState("all")
  const [result, setResult] = useState("all")
  const [machine, setMachine] = useState("all")
  const nodeLabel = useNodeLabel()
  const filters = { repo: repo === "all" ? undefined : repo, result: result === "all" ? undefined : result, node: machine === "all" ? undefined : machine }

  const pages = useInfiniteQuery({
    queryKey: ["runner-history", orgId, poolId, filters],
    queryFn: ({ pageParam }) => runners.jobs(orgId, poolId, token, { ...filters, limit: PAGE, before: pageParam || undefined }),
    initialPageParam: "",
    getNextPageParam: last => last.next || undefined,
    // A new filter keeps the rows on screen, dimmed, until its own arrive,
    // so the table swaps in place instead of emptying and jumping.
    placeholderData: keepPreviousData,
  })
  const loaded = useMemo(() => pages.data?.pages.flatMap(p => p.jobs) ?? [], [pages.data])

  // Jobs finished since the newest shown, kept above the loaded pages.
  const [fresh, setFresh] = useState<RunnerJob[]>([])
  const filterKey = [repo, result, machine].join("|")
  const [freshFor, setFreshFor] = useState(filterKey)
  if (filterKey !== freshFor) {
    setFreshFor(filterKey)
    setFresh([])
  }
  // While a filter's first page loads, the dimmed rows are the old filter's;
  // new jobs are fetched for the new filter only once its page is in.
  const settled = pages.isSuccess && !pages.isPlaceholderData
  const newest = (fresh[0] ?? loaded[0])?.finished_at
  const qc = useQueryClient()
  useQuery({
    queryKey: ["runner-fresh", orgId, poolId, filters, newest],
    queryFn: async () => {
      const page = await runners.jobs(orgId, poolId, token, { ...filters, after: newest, limit: 200 })
      if (page.jobs.length) {
        setFresh(f => [...page.jobs.filter(j => !f.some(x => x.id === j.id)), ...f])
        qc.invalidateQueries({ queryKey: ["runner-summary", orgId, poolId] })
      }
      return page
    },
    enabled: settled,
    refetchInterval: 5_000,
  })
  const shown = useMemo(() => {
    const seen = new Set(fresh.map(j => j.id))
    return [...fresh, ...loaded.filter(j => !seen.has(j.id))]
  }, [fresh, loaded])

  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <h2 className="text-sm font-semibold mr-auto">Jobs</h2>
        <OptionSelect label="Repository" value={repo} onChange={setRepo} options={[{ value: "all", label: "Every repository" }, ...(summary?.repos ?? []).map(r => ({ value: r, label: r }))]} />
        <OptionSelect label="Result" value={result} onChange={setResult} options={[{ value: "all", label: "Every result" }, ...(summary?.results ?? []).map(r => ({ value: r, label: r[0].toUpperCase() + r.slice(1) }))]} />
        <OptionSelect label="Machine" value={machine} onChange={setMachine} options={[{ value: "all", label: "Every machine" }, ...(summary?.nodes ?? []).map(m => ({ value: m, label: nodeLabel(m) }))]} />
      </div>
      <div className={`console-data-table quiet-surface rounded-xl border border-border overflow-hidden transition-opacity ${pages.isPlaceholderData ? "opacity-50" : ""}`} aria-busy={pages.isPlaceholderData}>
        <Table>
          <TableHeader>
            <TableRow className="hover:bg-transparent border-border/60">
              <TableHead className="text-xs font-medium text-muted-foreground w-32">Result</TableHead>
              <TableHead className="text-xs font-medium text-muted-foreground">Job</TableHead>
              <TableHead className="text-xs font-medium text-muted-foreground">Trigger</TableHead>
              <TableHead className="text-xs font-medium text-muted-foreground">Machine</TableHead>
              <TableHead className="text-xs font-medium text-muted-foreground text-right">Ran</TableHead>
              <TableHead className="text-xs font-medium text-muted-foreground text-right">Waited</TableHead>
              <TableHead className="text-xs font-medium text-muted-foreground w-32">Finished</TableHead>
              <TableHead className="w-10" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {pages.isLoading && !pages.isPlaceholderData && <TableRow><TableCell colSpan={8} className="py-8 text-center text-muted-foreground"><Loader2 className="inline size-4 animate-spin" /></TableCell></TableRow>}
            {!pages.isLoading && shown.length === 0 && <TableRow><TableCell colSpan={8} className="py-10 text-center text-sm text-muted-foreground">{filters.repo || filters.result || filters.node ? "No jobs match these filters." : "No jobs have finished in this pool yet."}</TableCell></TableRow>}
            {shown.map(j => (
              <TableRow key={j.id} className="border-border/40">
                <TableCell className="py-3"><ResultMark result={j.result} /></TableCell>
                <TableCell>
                  <div className="font-medium text-sm">{j.job_name}</div>
                  <div className="text-xs text-muted-foreground">{j.owner}/{j.repo} #{j.workflow_run_id}</div>
                </TableCell>
                <TableCell className="text-sm text-muted-foreground">{j.event.replace(/_/g, " ")}</TableCell>
                <TableCell className="text-sm">{j.node_name ? nodeLabel(j.node_name) : ""}</TableCell>
                <TableCell className="text-sm tabular-nums text-right">{formatDuration(secondsBetween(j.started_at, j.finished_at))}</TableCell>
                <TableCell className="text-sm tabular-nums text-right text-muted-foreground">{formatDuration(secondsBetween(j.queued_at, j.started_at))}</TableCell>
                <TableCell className="text-sm text-muted-foreground">{j.finished_at ? formatRelativeTime(new Date(j.finished_at)) : ""}</TableCell>
                <TableCell><a href={runURL(j)} target="_blank" rel="noreferrer" className="text-muted-foreground hover:text-foreground" aria-label="Open on GitHub"><ExternalLink className="size-4" /></a></TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      {pages.hasNextPage && (
        <div className="flex justify-center">
          <Button variant="outline" size="sm" onClick={() => pages.fetchNextPage()} disabled={pages.isFetchingNextPage}>
            {pages.isFetchingNextPage && <Loader2 className="size-3.5 animate-spin" />}Load more
          </Button>
        </div>
      )}
      {!pages.hasNextPage && shown.length > PAGE && <p className="text-center text-xs text-muted-foreground">That is every job kept. Jobs stay 30 days.</p>}
    </section>
  )
}

/** Which machines the pool's runners may use, and what each is doing for it. */
function Machines({ pool, byNode }: { pool: RunnerPool; byNode: Record<string, number> }) {
  const ran = byNode
  const names = [...new Set([...pool.nodes, ...Object.keys(pool.fits ?? {}), ...Object.keys(pool.placement ?? {}), ...Object.keys(ran)])].sort()
  const short = pool.capacity < pool.max_concurrent
  const nodeLabel = useNodeLabel()
  return (
    <section className="space-y-3">
      <div className="flex items-baseline gap-3">
        <h2 className="text-sm font-semibold">Machines</h2>
        <span className="text-xs text-muted-foreground">{pool.nodes.length ? `Only ${allowedMachines(pool, nodeLabel)}` : "Every machine that builds"}</span>
      </div>
      {short && (
        <p className="rounded-lg border border-amber-500/40 bg-amber-500/5 px-3 py-2 text-sm">
          {pool.capacity === 0
            ? `No machine this pool may use has room for a ${pool.size} runner now. Jobs wait until one has.`
            : `These machines have room for ${pool.capacity} ${pool.size} ${pool.capacity === 1 ? "runner" : "runners"} at once, fewer than the pool's maximum of ${pool.max_concurrent}. Jobs past ${pool.capacity} wait for room.`}
        </p>
      )}
      {names.length === 0
        ? <p className="text-sm text-muted-foreground">No runner of this pool has run anywhere yet.</p>
        : (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {names.map(n => {
              const now = pool.placement?.[n] ?? 0
              const allowed = pool.nodes.length === 0 || pool.nodes.includes(n)
              return (
                <div key={n} className={`quiet-surface rounded-xl border border-border p-4 ${allowed ? "" : "opacity-60"}`}>
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium text-sm">{nodeLabel(n)}</span>
                    {!allowed && <span className="text-xs text-muted-foreground">No longer chosen</span>}
                  </div>
                  <div className="mt-2 flex flex-wrap gap-x-6 gap-y-1 text-sm">
                    {allowed && <span><span className="tabular-nums font-medium">{pool.fits?.[n] ?? 0}</span> <span className="text-muted-foreground">fit at once</span></span>}
                    <span><span className="tabular-nums font-medium">{now}</span> <span className="text-muted-foreground">{now === 1 ? "runner now" : "runners now"}</span></span>
                    <span><span className="tabular-nums font-medium">{ran[n] ?? 0}</span> <span className="text-muted-foreground">jobs, 24 hours</span></span>
                  </div>
                </div>
              )
            })}
          </div>
        )}
    </section>
  )
}

function EditPoolDialog({ open, onOpenChange, pool, orgId, token }: { open: boolean; onOpenChange: (v: boolean) => void; pool: RunnerPool; orgId: string; token: string }) {
  const qc = useQueryClient()
  const [max, setMax] = useState(String(pool.max_concurrent))
  const [machines, setMachines] = useState<string[]>(pool.nodes)
  const [sandboxed, setSandboxed] = useState(pool.sandboxed)
  const [size, setSize] = useState<RunnerSizeName>(pool.size)
  const save = useMutation({
    mutationFn: () => runners.updatePool(orgId, pool.id, { max_concurrent: Number(max) || pool.max_concurrent, nodes: machines, sandboxed, size }, token),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["runner-pool", orgId, pool.id] }); qc.invalidateQueries({ queryKey: ["runner-pools", orgId] }); onOpenChange(false) },
  })
  return (
    <Dialog open={open} onOpenChange={v => { if (v) { setMax(String(pool.max_concurrent)); setMachines(pool.nodes); setSandboxed(pool.sandboxed); setSize(pool.size); save.reset() } onOpenChange(v) }}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Edit {pool.name}</DialogTitle>
          <DialogDescription>Runners already started stay where they are. New ones follow the change.</DialogDescription>
        </DialogHeader>
        <div className="space-y-5 py-1">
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
            <MachinePicker orgId={orgId} token={token} value={machines} onChange={setMachines} />
          </div>
          <label className="flex items-center justify-between gap-3 text-sm">
            <span><span className="font-medium">Sandboxed</span><span className="block text-xs text-muted-foreground">Each runner gets its own kernel.</span></span>
            <Switch checked={sandboxed} onCheckedChange={setSandboxed} />
          </label>
          {save.error && <p className="text-sm text-destructive">{save.error instanceof ApiError ? save.error.message : "Could not save"}</p>}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending}>{save.isPending && <Loader2 className="size-4 animate-spin" />}Save</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// Elapsed counts up each second on its own, so a waiting or running job's
// time moves between the list's refreshes without redrawing the rest.
function Elapsed({ since, className }: { since?: string; className?: string }) {
  const [now, setNow] = useState(() => new Date().toISOString())
  useEffect(() => {
    const t = setInterval(() => setNow(new Date().toISOString()), 1000)
    return () => clearInterval(t)
  }, [])
  return <span className={className}>{formatDuration(secondsBetween(since, now))}</span>
}

// openJobText says where an open job is: on its machine once running, its
// runner starting, or why it waits.
function openJobText(j: RunnerJob, p: RunnerPool, nodeLabel: (node: string) => string) {
  const on = j.node_name ? nodeLabel(j.node_name) : "a machine"
  if (j.started_at || j.runner_state === "running") return `on ${on}`
  if (j.runner_state === "starting") return j.node_name ? `runner starting on ${on}` : "runner starting"
  return p.runners >= p.max_concurrent ? "waiting, the pool is full" : "waiting for a runner"
}
