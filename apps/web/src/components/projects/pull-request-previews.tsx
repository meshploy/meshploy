import { useState } from "react"
import { Link, useNavigate } from "@tanstack/react-router"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowUpRight, Box, ExternalLink, GitPullRequest, Loader2, MoreHorizontal, RefreshCw, Settings, Trash2 } from "lucide-react"
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { OptionSelect } from "@/components/layout/option-select"
import { previews as previewsApi, projects as projectsApi } from "@/lib/api"
import type { Preview, PreviewSettingsInput, PreviewState } from "@/lib/api/previews"
import type { EnvironmentLevel } from "@/lib/api/projects"
import { useIsAdmin } from "@/store/org-store"
import { TermInfo } from "@/help/term"
import { livePoll } from "@/lib/live-poll"
import { cn, formatRelativeTime } from "@/lib/utils"

const building = (p: Preview) => p.status === "live" && (p.deployed_commit !== p.commit || p.services.some((s) => s.status === "deploying"))

/** On, and the pull requests not looked at yet with the settings as they are. */
const checking = (state: PreviewState | undefined) => !!state?.enabled && !state.settings?.checked_at

function usePreviewState(orgId: string, projectId: string, token: string) {
  return useQuery({
    queryKey: ["preview-settings", orgId, projectId],
    queryFn: () => previewsApi.settings(orgId, projectId, token),
    refetchInterval: livePoll<PreviewState>(checking),
  })
}

function usePreviews(orgId: string, projectId: string, token: string, enabled: boolean, soon = false) {
  return useQuery({
    queryKey: ["previews", orgId, projectId],
    queryFn: () => previewsApi.list(orgId, projectId, token),
    enabled,
    refetchInterval: livePoll<Preview[]>((list) => soon || list.some(building)),
  })
}

/**
 * The project's open pull requests and where each one runs. projectId is the
 * project itself, whichever of its levels is being viewed. Off, it offers
 * itself only where it could work: a repository whose pull requests can be read.
 */
export function PreviewsSection({ orgId, projectId, token, canUpdate }: { orgId: string; projectId: string; token: string; canUpdate: boolean }) {
  const qc = useQueryClient()
  const { data: state } = usePreviewState(orgId, projectId, token)
  const { data: list } = usePreviews(orgId, projectId, token, !!state?.enabled, checking(state))
  const sync = useMutation({
    // The check runs in the background, so this waits for it to be written
    // down, for a minute: making several previews can take longer.
    mutationFn: async () => {
      const before = state?.settings?.checked_at
      await previewsApi.sync(orgId, projectId, token)
      for (let i = 0; i < 30; i++) {
        const now = await previewsApi.settings(orgId, projectId, token)
        if (!now.enabled || now.settings?.checked_at !== before) return
        await new Promise((done) => setTimeout(done, 2_000))
      }
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["preview-settings", orgId, projectId] })
      qc.invalidateQueries({ queryKey: ["previews", orgId, projectId] })
    },
  })
  if (!state || (!state.enabled && (!state.repos.length || !canUpdate))) return null

  if (!state.enabled)
    return (
      <section aria-label="Pull request previews" className="quiet-surface flex flex-wrap items-center justify-between gap-4 rounded-xl border border-border bg-card p-5">
        <div className="flex min-w-0 items-start gap-3">
          <GitPullRequest className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          <div>
            <h2 className="text-sm font-semibold">See a pull request running before you merge it</h2>
            <p className="mt-1 text-sm text-muted-foreground">Each open pull request gets a temporary copy of this project at its own address.</p>
          </div>
        </div>
        <Button variant="outline" render={<Link to="/projects/$id/settings" params={{ id: projectId }} hash="project-previews" />}>Set up previews</Button>
      </section>
    )

  const settings = state.settings!
  const repos = new Set(list?.map((p) => p.repo))
  return (
    <section aria-labelledby="previews-heading" className="space-y-3">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 id="previews-heading" className="flex items-center gap-1.5 text-sm font-semibold">Pull request previews<TermInfo id="environments.preview" /></h2>
          <p className="mt-1 text-xs text-muted-foreground">
            Each open pull request runs in a copy of its own until it closes.
            {settings.checked_at && <> Checked {formatRelativeTime(new Date(settings.checked_at))}.</>}
          </p>
        </div>
        {canUpdate && (
          <div className="flex items-center gap-2">
            <Button size="sm" variant="outline" className="h-8 gap-1.5 text-xs" disabled={sync.isPending} onClick={() => sync.mutate()}>
              <RefreshCw className={cn("h-3.5 w-3.5", sync.isPending && "animate-spin")} />
              Check now
            </Button>
            <Button size="icon" variant="outline" className="h-8 w-8" aria-label="Preview settings" render={<Link to="/projects/$id/settings" params={{ id: projectId }} hash="project-previews" />}>
              <Settings className="h-3.5 w-3.5" />
            </Button>
          </div>
        )}
      </div>
      {settings.last_error && <p role="alert" className="whitespace-pre-line text-xs text-amber-400">The last check had a problem: {settings.last_error}</p>}
      {sync.isError && <p role="alert" className="text-xs text-destructive">{(sync.error as Error).message}</p>}
      <div className="env-board divide-y divide-border/60 rounded-xl border border-border">
        {list?.map((p) => <PreviewRow key={p.id} preview={p} orgId={orgId} projectId={projectId} token={token} showRepo={repos.size > 1} canUpdate={canUpdate} />)}
        {list?.length === 0 && (
          <p className="px-4 py-5 text-sm text-muted-foreground">
            {checking(state)
              ? "Looking for open pull requests…"
              : settings.last_error
              ? "No previews yet. They start once a check goes through."
              : state.repos.length
              ? <>No open pull requests in {state.repos.join(", ")}. A preview starts here within a few minutes of one opening.</>
              : <>No service here is built through a GitHub, GitLab or Gitea connection, so there are no pull requests to read.</>}
          </p>
        )}
      </div>
    </section>
  )
}

/** Why a connection may not comment, and what its provider needs to let it. */
function CommentsRefused({ name, by }: { name: string; by?: string }) {
  if (by === "gitlab" || by === "gitea") {
    return (
      <>
        {by === "gitlab" ? "GitLab" : "Gitea"} does not let the connection {name} comment.{" "}
        {by === "gitlab" ? "Its token needs the api scope." : "Its token needs write access to issue."} Connect it again in{" "}
        <Link to="/integrations" className="underline underline-offset-2">Integrations</Link> with one that has it.
      </>
    )
  }
  return (
    <>
      GitHub does not let the App {name} comment. In the App&apos;s settings, set Pull requests to Read and write, then approve the change where it is installed.{" "}
      <a href={`https://github.com/apps/${encodeURIComponent(name)}`} target="_blank" rel="noreferrer" className="underline underline-offset-2">Open the App</a>
    </>
  )
}

/** The preview a level is, at the top of that level's own overview. */
export function PreviewOverview({ orgId, projectId, levelId, token, canUpdate }: { orgId: string; projectId: string; levelId: string; token: string; canUpdate: boolean }) {
  const { data: list } = usePreviews(orgId, projectId, token, true)
  const preview = list?.find((p) => p.level_id === levelId)
  if (!preview) return null
  return (
    <div className="env-board rounded-xl border border-border">
      <PreviewRow preview={preview} orgId={orgId} projectId={projectId} token={token} showRepo canUpdate={canUpdate} here />
    </div>
  )
}

type Tone = "ok" | "busy" | "warn" | "bad" | "quiet"

function standing(p: Preview): { label: string; tone: Tone; note?: string } {
  switch (p.status) {
    case "waiting":
      return { label: "Waiting", tone: "quiet", note: "As many previews as allowed are running. This one starts when another closes." }
    case "idle":
      return { label: "Asleep", tone: "quiet", note: "Deleted after a while with no activity. The next push starts it again." }
    case "removed":
      return { label: "Deleted", tone: "quiet", note: "The next push starts it again." }
    case "failed":
      return { label: "Could not start", tone: "bad", note: p.error }
  }
  if (building(p)) return { label: "Building", tone: "busy", note: p.error }
  if (p.services.some((s) => s.status === "failed")) return { label: "Failed", tone: "bad", note: p.error }
  if (!p.services.some((s) => s.type === "application" && s.status === "running"))
    return p.error ? { label: "Not running", tone: "bad", note: p.error } : { label: "Stopped", tone: "quiet" }
  return p.error ? { label: "Partly live", tone: "warn", note: p.error } : { label: "Live", tone: "ok" }
}

const TONES: Record<Tone, string> = {
  ok: "border-emerald-500/20 bg-emerald-500/15 text-emerald-400",
  busy: "border-sky-500/20 bg-sky-500/15 text-sky-400",
  warn: "border-amber-500/20 bg-amber-500/15 text-amber-400",
  bad: "border-red-500/20 bg-red-500/15 text-red-400",
  quiet: "border-border/60 text-muted-foreground",
}

function PreviewRow({ preview: p, orgId, projectId, token, showRepo, canUpdate, here }: {
  preview: Preview
  orgId: string
  projectId: string
  token: string
  showRepo: boolean
  canUpdate: boolean
  /** Shown inside the preview itself. */
  here?: boolean
}) {
  const [deleting, setDeleting] = useState(false)
  const { label, tone, note } = standing(p)
  const [host, ...more] = p.hostnames
  const failed = p.services.filter((s) => s.status === "failed")
  return (
    <div className="px-4 py-3.5" data-testid="preview-row">
      <div className="flex items-start gap-3">
        <GitPullRequest className={cn("mt-0.5 size-4 shrink-0", p.level_id ? "text-primary" : "text-muted-foreground/60")} />
        <div className="grid min-w-0 flex-1 gap-x-6 gap-y-1.5 md:grid-cols-[minmax(0,1fr)_minmax(0,0.8fr)]">
          <div className="min-w-0">
            <a href={p.url} target="_blank" rel="noopener noreferrer" className="flex min-w-0 items-baseline gap-1.5 text-sm font-medium hover:underline">
              <span className="truncate">{p.title}</span>
              <span className="shrink-0 font-normal text-muted-foreground">#{p.number}</span>
            </a>
            <p className="mt-0.5 flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
              {showRepo && <><span className="truncate">{p.repo}</span><span aria-hidden>·</span></>}
              <span className="truncate font-mono text-[11px]" title={p.branch}>{p.branch}</span>
              <span className="shrink-0 font-mono text-[11px] text-muted-foreground/70">{p.commit.slice(0, 7)}</span>
              <span aria-hidden>·</span>
              <span className="shrink-0">{formatRelativeTime(new Date(p.last_activity_at))}</span>
            </p>
          </div>
          {host && (
            <div className="flex min-w-0 items-center gap-1.5 text-xs">
              <a href={`https://${host}`} target="_blank" rel="noopener noreferrer" className="flex min-w-0 items-center gap-1 text-primary hover:underline" aria-label={`Open ${host}`}>
                <ExternalLink className="h-3.5 w-3.5 shrink-0" />
                <span className="truncate">{host}</span>
              </a>
              {more.length > 0 && <span className="shrink-0 text-muted-foreground" title={more.join("\n")}>+{more.length}</span>}
            </div>
          )}
        </div>
        {/* As wide on every row, so the addresses line up. */}
        <span className="flex shrink-0 justify-end md:w-24">
          <span className={cn("mt-px inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px]", TONES[tone])}>
            {tone === "busy" && <Loader2 className="h-3 w-3 animate-spin" />}
            {label}
          </span>
        </span>
        <DropdownMenu>
          <DropdownMenuTrigger aria-label={`Actions for pull request ${p.number}`} className="-my-0.5 rounded-md p-1 text-muted-foreground outline-none hover:bg-muted/40 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring">
            <MoreHorizontal className="h-4 w-4" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[210px]">
            {p.level_id && !here && (
              <DropdownMenuItem className="gap-2 text-sm" render={<Link to="/projects/$id" params={{ id: p.level_id }} />}>
                <Box className="h-3.5 w-3.5" />Services and logs
              </DropdownMenuItem>
            )}
            <DropdownMenuItem className="gap-2 text-sm" render={<a href={p.url} target="_blank" rel="noopener noreferrer" />}>
              <ArrowUpRight className="h-3.5 w-3.5" />Open the pull request
            </DropdownMenuItem>
            {canUpdate && p.level_id && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem onClick={() => setDeleting(true)} className="gap-2 text-sm text-destructive">
                  <Trash2 className="h-3.5 w-3.5" />Delete preview
                </DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      {note && <p className={cn("mt-1.5 whitespace-pre-line pl-7 text-xs leading-relaxed", tone === "quiet" ? "text-muted-foreground" : tone === "bad" ? "text-red-400" : "text-amber-400")}>{note}</p>}
      {failed.length > 0 && p.level_id && (
        <p className="mt-1.5 pl-7 text-xs text-muted-foreground">
          {failed.map((s, i) => (
            <span key={s.id}>
              {i > 0 && ", "}
              <Link to="/projects/$id/services/$serviceId/deployments" params={{ id: p.level_id!, serviceId: s.id }} className="text-primary hover:underline">See why {s.name} failed</Link>
            </span>
          ))}
        </p>
      )}
      {deleting && <DeletePreviewDialog preview={p} orgId={orgId} projectId={projectId} token={token} here={here} onClose={() => setDeleting(false)} />}
    </div>
  )
}

function DeletePreviewDialog({ preview: p, orgId, projectId, token, here, onClose }: { preview: Preview; orgId: string; projectId: string; token: string; here?: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const remove = useMutation({
    mutationFn: () => previewsApi.remove(orgId, projectId, p.id, token),
    onSuccess: () => {
      // Deleted from inside, there is no page left to be on.
      if (here) navigate({ to: "/projects/$id", params: { id: projectId } })
      qc.invalidateQueries({ queryKey: ["previews", orgId, projectId] })
      onClose()
    },
  })
  return (
    <Dialog open onOpenChange={(o) => { if (!o && !remove.isPending) onClose() }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Delete the preview of #{p.number}?</DialogTitle>
          <DialogDescription>
            Its services, their data and its address go now. The pull request is not touched, and its next push starts a new preview.
          </DialogDescription>
        </DialogHeader>
        {remove.isError && <p className="text-xs text-destructive">{(remove.error as Error).message}</p>}
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={remove.isPending}>Cancel</Button>
          <Button variant="destructive" onClick={() => remove.mutate()} disabled={remove.isPending}>
            {remove.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            Delete preview
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// ─── Settings ────────────────────────────────────────────────────────────────

const numbers = (values: number[], now: number, label: (n: number) => string) =>
  [...new Set([...values, now])].sort((a, b) => a - b).map((n) => ({ value: String(n), label: label(n) }))

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`

/** Previews keep off production's databases, but not off its other services. */
function CallsProduction({ services }: { services: string[] }) {
  if (!services.length) return null
  const one = services.length === 1
  return (
    <p role="note" className="rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-xs leading-relaxed text-amber-700 dark:text-amber-400">
      Previews call {services.join(", ")} in production, {one ? "which uses" : "which use"} its real data. To keep them off it, give the level they copy its own copy of {one ? "it" : "them"}, and set any address typed into a variable there to that copy&apos;s.
    </p>
  )
}

/** Turning previews on, and how they are made. On the project, not on a level. */
export function PreviewSettingsSection({ orgId, projectId, token }: { orgId: string; projectId: string; token: string }) {
  const qc = useQueryClient()
  const isAdmin = useIsAdmin()
  const { data: state } = usePreviewState(orgId, projectId, token)
  const { data: list = [] } = usePreviews(orgId, projectId, token, !!state?.enabled)
  const { data: levels = [] } = useQuery({
    queryKey: ["environments", orgId, projectId],
    queryFn: () => projectsApi.environments(orgId, projectId, token),
  })
  // What the open dialog would do: turn on, turn off, or remake every preview.
  const [asking, setAsking] = useState<{ kind: "on" | "remake"; next: PreviewSettingsInput } | { kind: "off" } | null>(null)
  const done = () => {
    qc.invalidateQueries({ queryKey: ["preview-settings", orgId, projectId] })
    qc.invalidateQueries({ queryKey: ["previews", orgId, projectId] })
    setAsking(null)
  }
  const save = useMutation({ mutationFn: (next: PreviewSettingsInput) => previewsApi.save(orgId, projectId, next, token), onSuccess: done })
  const disable = useMutation({ mutationFn: () => previewsApi.disable(orgId, projectId, token), onSuccess: done })
  if (!state) return null

  const s = state.settings
  const lowest = levels[levels.length - 1]
  const base = levels.find((l) => l.project_id === s?.base_level_id)
  const running = list.filter((p) => p.level_id).length
  const change = (patch: Partial<PreviewSettingsInput>) => {
    const next = { base_level_id: s!.base_level_id, max_active: s!.max_active, idle_days: s!.idle_days, use_production_database: s!.use_production_database, comments_off: s!.comments_off, ...patch }
    save.reset()
    // Another level or another rule about data makes every preview again.
    const remakes = next.base_level_id !== s!.base_level_id || next.use_production_database !== s!.use_production_database
    if (remakes && (running > 0 || next.use_production_database)) setAsking({ kind: "remake", next })
    else save.mutate(next)
  }
  const pending = save.isPending || disable.isPending
  const error = (save.error ?? disable.error) as Error | null

  return (
    <section id="project-previews" className="console-section space-y-4">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h2 className="flex items-center gap-1.5 text-sm font-medium">Pull request previews<TermInfo id="environments.preview" /></h2>
          <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
            Each open pull request runs in a temporary copy of this project, at its own address. Every push updates it, and closing the pull request deletes it. Pull requests from forks get none, since their code comes from outside.
          </p>
        </div>
        <div className="shrink-0 pt-0.5">
          <Switch
            checked={state.enabled}
            disabled={pending || !lowest || (!state.enabled && !state.repos.length)}
            onCheckedChange={(on) => {
              save.reset()
              disable.reset()
              setAsking(on ? { kind: "on", next: { base_level_id: lowest.project_id, max_active: 5, idle_days: 7, use_production_database: false, comments_off: false } } : { kind: "off" })
            }}
            aria-label="Preview pull requests"
          />
        </div>
      </div>

      {!state.repos.length && (
        <p className="rounded-lg border border-border/60 bg-muted/20 p-3 text-xs leading-relaxed text-muted-foreground">
          Previews need a service built through a GitHub, GitLab or Gitea connection.{" "}
          <Link to="/integrations" className="text-primary hover:underline">Connect one in Integrations</Link>, then choose it as a service&apos;s source. Bitbucket is not supported yet.
        </p>
      )}

      {state.enabled && <CallsProduction services={state.production_services} />}

      {state.enabled && s && (
        <div className="divide-y divide-border/60 border-t border-border/60">
          <SettingRow title="Copy from" detail="The level whose services and variables a preview starts with. What that level does not have comes from the ones above it.">
            <OptionSelect label="Level to copy" value={s.base_level_id} onChange={(v) => change({ base_level_id: v })} options={levels.map((l) => ({ value: l.project_id, label: l.name }))} className="w-40" />
          </SettingRow>
          <SettingRow title="Run at once" detail="Past this, a pull request waits until another closes. Each one uses the machines like any other level does.">
            <OptionSelect label="Previews at once" value={String(s.max_active)} onChange={(v) => change({ max_active: Number(v) })} options={numbers([1, 2, 3, 5, 10, 20], s.max_active, (n) => plural(n, "preview"))} className="w-40" />
          </SettingRow>
          <SettingRow title="Delete when quiet" detail="With no activity on its pull request for this long, a preview is deleted. The next push starts it again.">
            <OptionSelect label="Days without activity" value={String(s.idle_days)} onChange={(v) => change({ idle_days: Number(v) })} options={numbers([1, 3, 7, 14, 30], s.idle_days, (n) => plural(n, "day"))} className="w-40" />
          </SettingRow>
          <SettingRow
            title="Comment on the pull request"
            detail={<>
              One comment with the preview&apos;s address and how its deployment went, kept up to date. Anyone who can read the repository sees it.
              {s.comments_refused && !s.comments_off && (
                <span role="alert" className="mt-1 block text-amber-600 dark:text-amber-400">
                  <CommentsRefused name={s.comments_refused} by={s.comments_refused_by} />
                </span>
              )}
            </>}
          >
            <Switch checked={!s.comments_off} disabled={pending} onCheckedChange={(v) => change({ comments_off: !v })} aria-label="Comment on the pull request" />
          </SettingRow>
          <SettingRow
            title="Use production's databases"
            detail={<>
              Off, a preview gets an empty database wherever it would use one of production&apos;s. On, unmerged code reads and writes production&apos;s data.
              {!isAdmin && " Only an owner or admin can turn this on."}
            </>}
          >
            <Switch checked={s.use_production_database} disabled={pending || (!isAdmin && !s.use_production_database)} onCheckedChange={(v) => change({ use_production_database: v })} aria-label="Let previews use production's databases" />
          </SettingRow>
        </div>
      )}
      {error && !asking && <p role="alert" className="text-xs text-destructive">{error.message}</p>}

      <Dialog open={asking !== null} onOpenChange={(open) => { if (!open && !pending) setAsking(null) }}>
        <DialogContent>
          {asking?.kind === "on" && <TurnOn asking={asking.next} levels={levels} repos={state.repos} production={asking.next.base_level_id === lowest?.project_id ? state.production_services : []} onChange={(next) => setAsking({ kind: "on", next })} />}
          {asking?.kind === "off" && (
            <DialogHeader>
              <DialogTitle>Turn previews off?</DialogTitle>
              <DialogDescription>
                {running ? running === 1 ? "The running preview and its data are deleted now." : `${running} running previews and their data are deleted now.` : "Nothing is running, so nothing is deleted."} The pull requests are not touched.
              </DialogDescription>
            </DialogHeader>
          )}
          {asking?.kind === "remake" && (
            <DialogHeader>
              <DialogTitle>
                {asking.next.use_production_database && !s?.use_production_database ? "Give previews production's data?" : "Make the previews again?"}
              </DialogTitle>
              <DialogDescription>
                {asking.next.use_production_database && !s?.use_production_database
                  ? "Code from any open pull request will read and write production's databases before anyone merges it. A bad migration there changes the real data. "
                  : asking.next.base_level_id !== s?.base_level_id
                    ? `Previews will be copies of ${levels.find((l) => l.project_id === asking.next.base_level_id)?.name} instead of ${base?.name}. `
                    : "Previews will get empty databases of their own again. "}
                {running > 0 && (running === 1 ? "The preview running now is deleted with its data, and built again." : `The ${running} previews running now are deleted with their data, and built again.`)}
              </DialogDescription>
            </DialogHeader>
          )}
          {error && <p role="alert" className="text-xs text-destructive">{error.message}</p>}
          <DialogFooter>
            <Button variant="outline" disabled={pending} onClick={() => setAsking(null)}>Cancel</Button>
            <Button
              variant={asking?.kind === "off" || (asking?.kind === "remake" && asking.next.use_production_database) ? "destructive" : "default"}
              disabled={pending}
              onClick={() => { if (asking?.kind === "off") disable.mutate(); else if (asking) save.mutate(asking.next) }}
            >
              {pending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {asking?.kind === "on" ? "Turn on" : asking?.kind === "off" ? "Turn off" : asking?.kind === "remake" && asking.next.use_production_database && !s?.use_production_database ? "Use production's data" : "Make them again"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  )
}

function TurnOn({ asking, levels, repos, production, onChange }: { asking: PreviewSettingsInput; levels: EnvironmentLevel[]; repos: string[]; production: string[]; onChange: (next: PreviewSettingsInput) => void }) {
  return (
    <>
      <DialogHeader>
        <DialogTitle>Preview pull requests</DialogTitle>
        <DialogDescription>
          Open pull requests in {repos.join(", ")} start building now, up to {asking.max_active} at once. Previews get empty databases, never production&apos;s.
        </DialogDescription>
      </DialogHeader>
      {levels.length > 1 && (
        <div className="space-y-1.5">
          <p className="text-xs text-muted-foreground">Copy from</p>
          <OptionSelect label="Level to copy" value={asking.base_level_id} onChange={(v) => onChange({ ...asking, base_level_id: v })} options={levels.map((l) => ({ value: l.project_id, label: l.name }))} className="w-full" />
          <p className="text-xs leading-relaxed text-muted-foreground">A preview starts with this level&apos;s services and variables.</p>
        </div>
      )}
      <CallsProduction services={production} />
    </>
  )
}

function SettingRow({ title, detail, children }: { title: string; detail: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3 py-4">
      <div className="min-w-0 flex-1 basis-64">
        <p className="text-sm font-medium">{title}</p>
        <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">{detail}</p>
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  )
}
