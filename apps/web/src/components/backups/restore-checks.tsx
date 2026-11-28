import { useMutation, useQueryClient } from "@tanstack/react-query"
import { CheckCircle2, Loader2, ShieldCheck, XCircle } from "lucide-react"
import {
  ApiError,
  backups as backupsApi,
  type ApiBackupConfig,
  type ApiDatabaseConfig,
  type RestoreCheck,
  type RestoreCheckEvery,
} from "@/lib/api"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { cn, formatBytes, formatRelativeTime } from "@/lib/utils"

type Engine = ApiDatabaseConfig["engine"]

/** What a restored copy holds, in its engine's words. */
export function heldText(c: RestoreCheck, engine?: Engine) {
  if (c.rows == null) return null
  const n = (v: number) => v.toLocaleString("en")
  if (c.tables == null) return `${n(c.rows)} ${c.rows === 1 ? "key" : "keys"}`
  const [table, row] = engine === "mongodb" ? ["collection", "document"] : ["table", "row"]
  // SQL engines estimate their rows; a collection's documents are counted.
  const about = engine === "mongodb" ? "" : "about "
  return `${n(c.tables)} ${c.tables === 1 ? table : table + "s"}, ${about}${n(c.rows)} ${c.rows === 1 ? row : row + "s"}`
}

function seconds(s: number) {
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`
}

const everyLabel: Record<RestoreCheckEvery, string> = {
  daily: "Daily",
  weekly: "Weekly",
  off: "Off",
}

const sentence = (s: string) => (s ? s[0].toUpperCase() + s.slice(1) : s)

/**
 * A database's restore checks: each a backup restored into a scratch copy
 * of the database, counted and thrown away, which proves the backup brings
 * the data back without touching the database.
 */
export function RestoreChecks({
  checks,
  configs,
  engine,
  orgId,
  projectId,
  serviceId,
  token,
}: {
  checks: RestoreCheck[]
  configs: ApiBackupConfig[]
  engine?: Engine
  orgId: string
  projectId: string
  serviceId: string
  token: string
}) {
  const qc = useQueryClient()
  // The schedule whose backup is newest is the one a check restores.
  const newest = [...configs]
    .filter((c) => c.last_backup_status === "success" && c.last_backup_at)
    .sort((a, b) => (b.last_backup_at ?? "").localeCompare(a.last_backup_at ?? ""))[0]
  const running = checks.some((c) => c.status === "running")
  const check = useMutation({
    mutationFn: () => backupsApi.checkRestore(orgId, projectId, serviceId, newest!.id, token),
    onSettled: () =>
      qc.invalidateQueries({
        queryKey: ["restore-checks", orgId, projectId, serviceId],
      }),
  })
  // How often is one setting for the database: each schedule's backups are
  // checked alike.
  const every: RestoreCheckEvery = (newest ?? configs[0])?.restore_checks ?? "daily"
  const setEvery = useMutation({
    mutationFn: (v: RestoreCheckEvery) =>
      Promise.all(configs.map((c) => backupsApi.update(orgId, projectId, serviceId, c.id, { restore_checks: v }, token))),
    onSettled: () =>
      qc.invalidateQueries({
        queryKey: ["backups", orgId, projectId, serviceId],
      }),
  })

  return (
    <section aria-labelledby="restore-checks" className="resource-panel p-6">
      <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
        <div className="max-w-[62ch]">
          <h2 id="restore-checks" className="text-sm font-medium">
            Restore checks
          </h2>
          <p className="mt-1 text-xs text-muted-foreground">
            {every === "off"
              ? "Backups are checked only when you ask. A check restores the newest one into a scratch copy of this database, counts what came back and throws the copy away."
              : `After a backup, at most once a ${every === "weekly" ? "week" : "day"}, Meshploy restores it into a scratch copy of this database, counts what came back and throws the copy away.`}{" "}
            The database itself is never touched, and the copy uses at most one CPU core, giving way to your apps.
          </p>
        </div>
        <div className="flex items-center gap-2">
          {configs.length > 0 && (
            <Select value={every} onValueChange={(v) => v && v !== every && setEvery.mutate(v as RestoreCheckEvery)}>
              <SelectTrigger
                size="sm"
                aria-label="How often backups are checked"
                className="h-[34px]! min-h-[34px]! w-[6.5rem] py-0 text-[0.8rem]"
                disabled={setEvery.isPending}
              >
                <SelectValue>{everyLabel[every]}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {(["daily", "weekly", "off"] as const).map((v) => (
                  <SelectItem key={v} value={v}>
                    {everyLabel[v]}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          <Button
            size="sm"
            variant="outline"
            className="gap-1.5"
            disabled={!newest || running || check.isPending}
            title={!newest ? "There is no successful backup to check yet." : undefined}
            onClick={() => check.mutate()}
          >
            {running || check.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <ShieldCheck className="size-3.5" />}
            {running ? "Checking…" : "Check now"}
          </Button>
        </div>
      </div>
      {setEvery.isError && (
        <p role="alert" className="mt-3 text-xs text-destructive">
          {setEvery.error instanceof ApiError ? setEvery.error.detail : "The setting could not be saved. Try again."}
        </p>
      )}
      {check.isError && (
        <p role="alert" className="mt-3 text-xs text-destructive">
          {check.error instanceof ApiError ? check.error.detail : "The check could not start. Try again."}
        </p>
      )}

      {checks.length === 0 ? (
        <p className="mt-5 text-xs text-muted-foreground">
          {newest
            ? "No backup has been checked yet. The next one is checked after it is taken."
            : "Checks start once a backup has been taken."}
        </p>
      ) : (
        <ol className="mt-5 divide-y divide-border/60 border-y border-border/60">
          {checks.map((c) => (
            <CheckRow key={c.id} c={c} engine={engine} />
          ))}
        </ol>
      )}
    </section>
  )
}

function CheckRow({ c, engine }: { c: RestoreCheck; engine?: Engine }) {
  const held = heldText(c, engine)
  return (
    <li className="grid grid-cols-[16px_minmax(0,1fr)] gap-x-3 py-3 text-sm sm:grid-cols-[16px_minmax(0,1fr)_auto]">
      <span className="pt-0.5">
        {c.status === "running" ? (
          <Loader2 className="size-4 animate-spin text-muted-foreground" aria-label="Running" />
        ) : c.status === "passed" ? (
          <CheckCircle2 className="size-4 text-emerald-400" aria-label="Passed" />
        ) : (
          <XCircle className="size-4 text-destructive" aria-label="Failed" />
        )}
      </span>
      <div className="min-w-0">
        <p>
          {c.status === "running" ? "Restoring" : c.status === "passed" ? "Restored" : "Did not restore"}
          {c.key && (
            <span className="text-muted-foreground">
              {" "}
              the backup of{" "}
              {new Date(c.backup_at).toLocaleString("en", {
                month: "short",
                day: "numeric",
                hour: "2-digit",
                minute: "2-digit",
                hourCycle: "h23",
              })}
              {c.bytes > 0 && `, ${formatBytes(c.bytes)}`}
            </span>
          )}
        </p>
        {c.status === "passed" && (
          <p className="mt-0.5 text-xs text-muted-foreground">
            {held ? `${held} came back` : "It came back"}, in {seconds(c.restore_seconds)}
          </p>
        )}
        {c.status === "failed" && c.error && <p className="mt-0.5 break-words text-xs text-destructive">{sentence(c.error)}</p>}
      </div>
      <span className={cn("col-start-2 mt-1 text-xs text-muted-foreground sm:col-start-3 sm:mt-0 sm:pt-0.5 sm:text-right")}>
        {c.status === "running" ? "started " : ""}
        {formatRelativeTime(new Date(c.finished_at ?? c.started_at))}
        {c.manual && " · asked for"}
      </span>
    </li>
  )
}
