import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Check, KeyRound, Loader2, TriangleAlert } from "lucide-react"
import { TermInfo } from "@/help/term"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { SegmentedControl } from "@/components/ui/segmented-control"
import { services as servicesApi, type ApiDatabaseConfig, type ApiPasswordHolder, type ApiService } from "@/lib/api"
import { ReauthCancelled } from "@/store/reauth-store"

// What the API accepts: it travels inside connection URLs as it is.
const FORMAT = /^[A-Za-z0-9][A-Za-z0-9._~-]{11,127}$/
// These keep their password with their data, so only a running one can change it.
const NEEDS_RUNNING = ["postgres", "mysql", "mongodb"]
const KINDS: Record<ApiPasswordHolder["kind"], string> = {
  service: "Service", job: "Job", variable_group: "Variable group", config_file: "Config file", stack: "Stack",
}

/** Gives a database a new password, saying first what it reaches and what it does not. */
export function ChangePassword({ service, dc, orgId, projectId, token }: { service: ApiService; dc: ApiDatabaseConfig; orgId: string; projectId: string; token: string }) {
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const [mode, setMode] = useState<"generate" | "choose">("generate")
  const [password, setPassword] = useState("")
  const stopped = service.status !== "running"
  const blocked = stopped && NEEDS_RUNNING.includes(dc.engine)

  const { data: uses, isPending: usesPending, error: usesError, refetch } = useQuery({
    queryKey: ["database-password-uses", orgId, projectId, service.id],
    queryFn: () => servicesApi.databasePasswordUses(orgId, projectId, service.id, token),
    enabled: open && !blocked,
    staleTime: 0,
  })
  const { mutate: change, data: changed, isPending, error, reset } = useMutation({
    mutationFn: () => servicesApi.changeDatabasePassword(orgId, projectId, service.id, mode === "choose" ? password : "", token),
    onSuccess: () => {
      setPassword("")
      for (const key of ["database-config", "service", "deployments"]) qc.invalidateQueries({ queryKey: [key, orgId, projectId, service.id] })
      for (const key of ["services", "variable-groups"]) qc.invalidateQueries({ queryKey: [key, orgId] })
    },
  })

  const close = () => { setOpen(false); setMode("generate"); setPassword(""); reset() }
  const wrong = mode === "choose" && password !== "" && !FORMAT.test(password)
  const ready = !blocked && !!uses && (mode === "generate" || FORMAT.test(password))
  const shown = changed?.uses ?? uses

  return (
    <>
      <Button size="sm" variant="outline" onClick={() => setOpen(true)}><KeyRound className="size-3.5" />Change password</Button>
      <Dialog open={open} onOpenChange={(o) => { if (!o && !isPending) close() }}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              {changed ? `${service.name} has a new password` : `Change the password of ${service.name}`}
              {!changed && <TermInfo id="databases.change-password" />}
            </DialogTitle>
            <DialogDescription>
              {changed
                ? changed.deployment
                  ? "The database is restarting, and then what connects to it is redeployed."
                  : "It is stopped, and uses the new password when it next starts."
                : stopped
                  ? "Use this when the old password may have leaked."
                  : "Use this when the old password may have leaked. The database restarts, which closes every open connection, so expect a short interruption."}
            </DialogDescription>
          </DialogHeader>

          <div className="space-y-5 text-sm">
            {blocked && (
              <p role="alert" className="rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2.5 text-xs">
                Start the database first. Its password is kept with its data, and only a running database can change it.
              </p>
            )}

            {!blocked && !changed && (
              <section className="space-y-2.5">
                <SegmentedControl value={mode} onValueChange={setMode} options={[{ value: "generate", label: "Generate one" }, { value: "choose", label: "Choose my own" }]} />
                {mode === "choose" && (
                  <>
                    <Input autoFocus autoComplete="new-password" spellCheck={false} aria-label="New password" aria-invalid={wrong} aria-describedby="password-rule" className="font-mono" value={password} onChange={(e) => setPassword(e.target.value)} />
                    <p id="password-rule" className={wrong ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
                      12 to 128 letters, digits and - _ . ~ starting with a letter or digit.
                    </p>
                  </>
                )}
              </section>
            )}

            {!blocked && usesPending && !shown && (
              <p className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="size-3.5 animate-spin" />Looking for what uses this password…</p>
            )}
            {usesError && !shown && (
              <div role="alert" className="flex items-center gap-3 text-xs text-destructive">
                <span className="flex-1">Could not list what uses this password, so it cannot be changed yet: {usesError.message}</span>
                <Button size="sm" variant="outline" onClick={() => refetch()}>Try again</Button>
              </div>
            )}

            {shown && shown.by_hand.length > 0 && (
              <section className="space-y-2 rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2.5" data-testid="password-by-hand">
                <h3 className="flex items-center gap-2 text-sm font-medium"><TriangleAlert className="size-4 text-amber-400" />Left for you to change</h3>
                <ul className="max-h-48 space-y-2 overflow-y-auto">
                  {shown.by_hand.map((h, i) => (
                    <li key={i} className="text-xs"><Holder h={h} /><p className="mt-0.5 text-muted-foreground first-letter:uppercase">{h.note}.</p></li>
                  ))}
                </ul>
              </section>
            )}
            {shown && (
              <section className="space-y-2" data-testid="password-updated">
                <h3 className="text-sm font-medium">{changed ? "Given the new password" : "Gets the new password"}</h3>
                {shown.updated.length === 0
                  ? <p className="text-xs text-muted-foreground">Nothing else in this project uses it.</p>
                  : (
                    <ul className="max-h-48 divide-y divide-border/50 overflow-y-auto rounded-lg border border-border">
                      {shown.updated.map((h, i) => (
                        <li key={i} className="flex items-center justify-between gap-3 px-3 py-2 text-xs">
                          <Holder h={h} />
                          <span className="shrink-0 text-muted-foreground">{h.kind === "job" ? "from its next run" : stopped ? "at its next deploy" : "redeployed"}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                <p className="text-xs text-muted-foreground">Anything outside this project that connects with the old password needs the new one too.</p>
              </section>
            )}
            {error && !(error instanceof ReauthCancelled) && <p role="alert" className="text-xs text-destructive">{error.message}</p>}
          </div>

          <DialogFooter>
            {changed ? (
              <>
                {changed.deployment && (
                  <Link to="/projects/$id/services/$serviceId/deployments" params={{ id: projectId, serviceId: service.id }} className="inline-flex items-center px-3 text-sm text-primary">See its progress</Link>
                )}
                <Button onClick={close}><Check className="size-3.5" />Done</Button>
              </>
            ) : (
              <>
                <Button variant="outline" disabled={isPending} onClick={close}>Cancel</Button>
                <Button disabled={!ready || isPending} onClick={() => change()}>
                  {isPending && <Loader2 className="size-3.5 animate-spin" />}
                  {stopped ? "Change password" : "Change password and restart"}
                </Button>
              </>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

function Holder({ h }: { h: ApiPasswordHolder }) {
  return (
    <span className="min-w-0 truncate">
      <span className="font-medium text-foreground">{h.name}</span>
      <span className="text-muted-foreground"> · {KINDS[h.kind]} in {h.level}</span>
    </span>
  )
}
