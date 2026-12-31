import { useEffect, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { AlertCircle, ArrowRight, Check, ChevronDown, ChevronRight, Loader2, Power, RotateCcw, Server, type LucideIcon } from "lucide-react"
import { system as systemApi, type K3sMachine, type K3sSettings, type K3sStatus } from "@/lib/api/system"
import { ApiError } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { ReauthCancelled } from "@/store/reauth-store"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { ErrorLine, Section } from "@/components/services/form-primitives"
import { TermInfo } from "@/help/term"
import { cn, formatRelativeTime } from "@/lib/utils"

const short = (release: string) => release.replace(/\+k3s1$/, "")
const hourLabel = (hour: number) => `${String(hour).padStart(2, "0")}:00`

/**
 * The cluster's k3s, machine by machine, and its upgrade. Every member reads
 * which release runs; the machines and the controls are the server owner's.
 */
export function K3sSection() {
  const token = useAuthStore((s) => s.token)!
  const qc = useQueryClient()
  const [asked, setAsked] = useState<Asked | undefined>(() => JSON.parse(sessionStorage.getItem(STARTING) ?? "null") ?? undefined)

  const [showLog, setShowLog] = useState(false)

  const { data, isError } = useQuery({
    queryKey: ["system-k3s", asked?.id],
    queryFn: () => systemApi.k3s(token, asked?.id),
    placeholderData: (previous) => previous,
    refetchInterval: ({ state }) => (state.data && (underWay(state.data) || (asked && !answered(state.data)) || starting(state.data, asked)) ? 3_000 : 60_000),
  })
  const onSuccess = () => qc.invalidateQueries({ queryKey: ["system-k3s"] })
  const upgrade = useMutation({
    mutationFn: ({ release }: { release: string; after?: string }) => systemApi.upgradeK3s(release, token),
    onSuccess: ({ request }, { after }) => {
      const upgrade: Asked = { id: request, after }
      sessionStorage.setItem(STARTING, JSON.stringify(upgrade))
      setAsked(upgrade)
      return onSuccess()
    },
  })
  const save = useMutation({
    mutationFn: (settings: K3sSettings) => systemApi.setK3sSettings(settings, token),
    onSuccess: ({ request }, settings) => { setAsked({ id: request, settings }); return onSuccess() },
  })

  const soon = !!data && starting(data, asked)
  useEffect(() => {
    if (data && !soon) sessionStorage.removeItem(STARTING)
  }, [data, soon])

  const report = data?.report
  if (!data) {
    return isError ? (
      <Section title="Kubernetes (k3s)" subtitle="Which k3s the gateway runs could not be read.">
        <ErrorLine text="Could not reach the gateway. This page tries again every minute." />
      </Section>
    ) : null
  }
  if (!report) {
    return (
      <Section title="Kubernetes (k3s)" subtitle="The gateway has not said yet which k3s it runs.">
        {data.owner && !data.enabled && <TurnOn command="host" />}
      </Section>
    )
  }

  const busy = underWay(data) || soon || upgrade.isPending
  const failed = failedHere(data)
  const refused = data.request?.state === "failed" ? data.request.error : undefined
  const lost = !!asked && !asked.settings && data.request?.state === "succeeded" && data.run?.id === asked.after && !soon
  const cannotSend = [upgrade.error, save.error].find((e) => e && !(e instanceof ReauthCancelled))
  const error = refused ?? (lost ? "The upgrade did not start. On the gateway, see: sudo journalctl -u meshploy-k3s-upgrade" : undefined) ?? (cannotSend && (cannotSend instanceof ApiError ? cannotSend.detail : "Could not reach the server."))
  // The gateway reports its settings once a minute: until then, what was asked.
  const reported = !!data.request?.finished_at && Date.parse(report.checked_at) > Date.parse(data.request.finished_at)
  const settings = (save.isPending ? save.variables : refused || reported ? undefined : asked?.settings) ?? report.settings
  const locked = !data.enabled || !!report.updater_off
  // One request is followed at a time: the upgrade's, until it starts.
  const settingsDisabled = locked || save.isPending || soon
  const unexplained = !(report.machines ?? []).some((m) => failureOf(m, data))

  return (
    <Section
      title="Kubernetes (k3s)"
      subtitle={soon ? ABOUT_TO_START : summary(data)}
      action={
        data.owner && report.next && !report.needs_meshploy && !busy && !notAllBack(data) && (
          <Button size="sm" variant={failed ? "outline" : "default"} disabled={locked} onClick={() => upgrade.mutate({ release: report.next!, after: data.run?.id })}>
            {failed ? "Try again" : `Upgrade to ${short(report.next)}`}
          </Button>
        )
      }
    >
      {error && <ErrorLine text={error} />}
      {data.owner && unexplained && stillWrong(data) && <ErrorLine text={data.run!.error} />}

      {data.owner && (notAllBack(data) || catchUpLeft(data)) && (
        <p className="text-xs text-muted-foreground">
          Once the cause is fixed, finish going back on the gateway with{" "}
          <code className="font-mono">sudo meshploy k3s rollback</code>
          {stranded(data) && ". It restores the cluster's database, which is why changes are refused."}
        </p>
      )}

      {data.owner && !!report.machines?.length && (
        <Table data-testid="k3s-machines">
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead className="pl-0">Machine</TableHead>
              <TableHead>Release</TableHead>
              <TableHead>State</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {report.machines.map((m) => <MachineRow key={m.name} machine={m} status={data} />)}
          </TableBody>
        </Table>
      )}

      {data.owner && !!data.run?.log?.length && (
        <div className="text-xs text-muted-foreground">
          <Button variant="ghost" size="sm" className="-ml-2.5" onClick={() => setShowLog(!showLog)} aria-expanded={showLog}>
            {showLog ? <ChevronDown /> : <ChevronRight />}
            {data.live ? "Steps so far" : `Last upgrade, ${formatRelativeTime(new Date(data.run.finished_at))}`}
          </Button>
          {showLog && <pre className="mt-2 overflow-x-auto rounded-md bg-muted/50 p-3 font-mono">{data.run.log.join("\n")}</pre>}
        </div>
      )}

      {data.owner && (
        <div className="flex flex-wrap items-center gap-3 border-t border-border/60 pt-4">
          <Switch
            aria-label="Take patches at night"
            checked={settings.auto}
            disabled={settingsDisabled}
            onCheckedChange={(auto) => save.mutate({ ...settings, auto })}
          />
          <div className="min-w-0 flex-1 basis-52">
            <p className="flex items-center gap-1.5 text-sm">Take patches at night <TermInfo id="nodes.k3s-auto" /></p>
            <p className="text-xs text-muted-foreground">Validated patches only. A new Kubernetes minor always waits for you.</p>
          </div>
          <div className="flex items-center gap-2">
            <span className="text-xs text-muted-foreground">starts at</span>
            <Select value={String(settings.hour)} disabled={settingsDisabled} onValueChange={(v) => v && save.mutate({ ...settings, hour: Number(v) })}>
              <SelectTrigger size="sm" aria-label="Hour, on the server's clock" title="On the server's clock">
                <SelectValue>{hourLabel(settings.hour)}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {Array.from({ length: 24 }, (_, hour) => (
                  <SelectItem key={hour} value={String(hour)}>{hourLabel(hour)}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          {settings.auto && report.night_blocked && (
            <p className="basis-full text-xs text-next">The last patch did not start that night: {report.night_blocked}</p>
          )}
          {locked && <TurnOn command={data.enabled ? "updater" : "host"} />}
        </div>
      )}
    </Section>
  )
}

function TurnOn({ command }: { command: "updater" | "host" }) {
  return (
    <p className="basis-full text-xs text-muted-foreground">
      Upgrades are off on the gateway. Turn them on there with{" "}
      <code className="font-mono">sudo meshploy {command} start</code>
    </p>
  )
}

function MachineRow({ machine, status }: { machine: K3sMachine; status: K3sStatus }) {
  const { icon: Icon, tone, text, version } = stateOf(machine, status)
  return (
    <TableRow className="hover:bg-transparent">
      <TableCell className="pl-0">
        <span className="flex items-center gap-2">
          <Server className="size-3.5 shrink-0 text-muted-foreground" />
          {machine.name}
          {machine.server && <span className="text-xs text-muted-foreground">server</span>}
        </span>
      </TableCell>
      <TableCell className="font-mono text-xs">{short(version ?? machine.version)}</TableCell>
      <TableCell className="whitespace-normal">
        <span className="flex items-center gap-2">
          <Icon className={cn("size-3.5 shrink-0", tone, Icon === Loader2 && "animate-spin motion-reduce:animate-none")} />
          {text}
        </span>
      </TableCell>
    </TableRow>
  )
}

/** The last thing asked of the server, which the host agent answers later: settings, or an upgrade after that run. */
type Asked = { id: string; settings?: K3sSettings; after?: string }

/** Where an upgrade that has not started yet is kept, for a page loaded again meanwhile. */
const STARTING = "k3s-upgrade-asked"

const ABOUT_TO_START = "The gateway is about to start the upgrade."

/** An upgrade was asked for and shows nowhere yet. It checks the cluster first; past three minutes it did not start. */
function starting(s: K3sStatus, asked?: Asked) {
  if (!asked || asked.settings || s.run?.id !== asked.after || s.request?.state === "failed") return false
  const taken = s.request?.finished_at
  return !taken || !s.report || Date.parse(s.report.checked_at) - Date.parse(taken) < 180_000
}

const answered = (s: K3sStatus) => s.request?.state === "succeeded" || s.request?.state === "failed"

/**
 * Asked for, running, or over since the gateway last looked at its machines.
 * One that could not take everything back is over: the gateway may not look again.
 */
function underWay({ pending, live, run, report }: K3sStatus) {
  return pending || live || (!notAllBack({ run }) && !!run?.finished_at && !!report && new Date(run.finished_at) > new Date(report.checked_at))
}

/** The last upgrade failed and not everything went back: another try would forget what is left. */
function notAllBack({ run }: Pick<K3sStatus, "run">) {
  return run?.state === "failed" && !run.rolled_back
}

/** The gateway is still on another minor: no change is taken until it is back. */
function stranded(s: K3sStatus) {
  return notAllBack(s) && !!s.run!.stranded
}

/** A machine brought to the release alone could neither follow nor go back. */
function catchUpLeft({ run }: K3sStatus) {
  return run?.state !== "running" && !!run?.catch_up
}

/** The release still offered is one that failed on this cluster. */
function failedHere(s: K3sStatus) {
  return !underWay(s) && s.run?.state === "failed" && s.run.to === s.report?.next
}

/** The last upgrade left an error that still matters: not one taken back since, for a release no longer offered. */
function stillWrong(s: K3sStatus) {
  return !underWay(s) && !!s.run?.error && (!s.run.rolled_back || failedHere(s))
}

/** What failed on this machine, or kept it from going back, without its name in front. */
function failureOf(m: K3sMachine, s: K3sStatus) {
  if (!stillWrong(s)) return undefined
  const name = m.server ? "the server" : m.name
  const lines = s.run!.error.split("\n")
  const stuck = lines.find((line) => line.startsWith(`${name} did not go back: `))
  if (stuck) return stuck.slice(name.length + 1).replace(/^d/, "D")
  if (s.run!.failed_on !== m.name) return undefined
  return lines[0].startsWith(`${name}: `) ? lines[0].slice(name.length + 2) : lines[0]
}

function summary(s: K3sStatus) {
  const { run } = s
  const report = s.report!
  const current = short(report.current)
  if (s.pending) return ABOUT_TO_START
  if (s.live && run!.catch_up) return `Bringing ${run!.catch_up.machine || "a machine"} to ${current}. Changes are refused for a few minutes; a push deploys after.`
  if (s.live) return `Upgrading to ${short(run!.to)}. Changes are refused for a few minutes; a push deploys after.`
  if (underWay(s)) return "Checking every machine after the upgrade."
  if (failedHere(s) || notAllBack(s)) {
    return run!.rolled_back
      ? `${short(run!.to)} did not work here: everything is back on ${short(run!.from)}`
      : `${short(run!.to)} did not work here, and not every machine went back to ${short(run!.from)}${stranded(s) ? ". Changes are refused until the gateway is back, and pushes deploy after." : ""}`
  }
  if (report.next && report.needs_meshploy) return `${current}. ${short(report.next)} needs Meshploy ${report.needs_meshploy}: upgrade Meshploy first.`
  if (report.next) return `${short(report.next)} is ready, you run ${current}. Apps keep running; changes are refused for a few minutes, and a push deploys after.`
  if (report.error) return `${current}. The validated releases could not be read, so none is offered.`
  if (report.too_old_for) return `${current} is too old to be upgraded: the validated releases start at ${short(report.too_old_for)}, and k3s moves one minor at a time.`
  if (run?.state === "succeeded" && run.to === report.current) return `${current}, upgraded ${formatRelativeTime(new Date(run.finished_at))}`
  return `${current}, no newer validated release`
}

type MachineState = { icon: LucideIcon; tone: string; text: string; version?: string }

function stateOf(m: K3sMachine, s: K3sStatus): MachineState {
  const { run } = s
  const report = s.report!
  const done = { icon: Check, tone: "text-ok" }
  const waits = { icon: ArrowRight, tone: "text-muted-foreground" }
  const off = { icon: Power, tone: "text-muted-foreground", text: report.updater_off ? "Off: stays on this release, the updater is off" : "Off: updated when it is back" }

  const working = { icon: Loader2, tone: "text-next" }
  if (s.live && run?.catch_up) {
    if (run.catch_up.machine === m.name) return { ...working, text: "Updating" }
  } else if (s.live && run) {
    const moved = run.moved ?? []
    const touched = m.server ? run.server_moved : moved.includes(m.name)
    if (!touched) return m.online ? { ...waits, text: "Waiting" } : off
    // Once the error is set, everything that moved is on its way back.
    if (run.error) return { ...working, text: "Going back" }
    const last = m.server ? moved.length === 0 : moved.at(-1) === m.name
    return last ? { ...working, text: "Updating" } : { ...done, text: "Done", version: run.to }
  }
  // The report is from before the upgrade until the gateway looks again.
  if (!s.pending && underWay(s)) return { ...working, text: "Checking" }
  const why = failureOf(m, s)
  if (why) return { icon: AlertCircle, tone: "text-destructive", text: why }
  if (failedHere(s) || notAllBack(s)) {
    if (m.server ? run!.server_moved : run!.moved?.includes(m.name)) return { icon: RotateCcw, tone: "text-muted-foreground", text: "Went back" }
    if (notAllBack(s)) return m.online ? { ...waits, text: "Waits until every machine is back" } : { ...off, text: "Off" }
  }
  if (report.reboot?.includes(m.name)) return { icon: Power, tone: "text-next", text: "Restart it to finish" }
  if (!m.online) return report.next || report.behind?.includes(m.name) ? off : { ...off, text: "Off" }
  if (report.next && !report.needs_meshploy) return m.server ? { icon: ArrowRight, tone: "text-next", text: "Goes first" } : { ...waits, text: "Then this one" }
  if (m.version !== report.current) return { ...waits, text: "On another release than the server" }
  if (report.too_old_for) return { icon: AlertCircle, tone: "text-next", text: "Too old for the validated releases" }
  return { ...done, text: "Up to date" }
}
