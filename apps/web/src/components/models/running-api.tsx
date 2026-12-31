import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Check, KeyRound, Loader2, Send } from "lucide-react"
import { TermInfo } from "@/help/term"
import { ResourceFact } from "@/components/layout/resource-workbench"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Section, inputCls } from "@/components/services/form-primitives"
import { models as modelsApi, type ApiModelApi, type ApiModelCaller } from "@/lib/api"
import { ReauthCancelled } from "@/store/reauth-store"

/** An app a model runs as: how others call it, a try, and its key. */
export function RunningApi({ api, orgId, token }: { api: ApiModelApi; orgId: string; token: string }) {
  const project = api.level_id
  const running = api.status === "running"
  return (
    <Section title="Running as an API" subtitle={running ? undefined : api.status === "stopped" ? "It is stopped." : api.status === "failed" ? "It is not running. Its deployments say why." : "It is starting, and downloads the model first if its machine does not have it."}>
      <div data-testid="running-api">
        <ResourceFact label="App"><Link to="/projects/$id/services/$serviceId" params={{ id: project, serviceId: api.service_id }} className="underline underline-offset-2">{api.name}</Link></ResourceFact>
        <ResourceFact label="Address"><code className="break-all">{api.url}</code></ResourceFact>
        <ResourceFact label="Model name"><code>{api.model}</code></ResourceFact>
        {api.variable_group_id && (
          <ResourceFact label="Variable group"><Link to="/projects/$id/variables/$groupId" params={{ id: project, groupId: api.variable_group_id }} className="underline underline-offset-2">{api.variable_group}</Link></ResourceFact>
        )}
        <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
          <p className="min-w-0 flex-1 text-xs text-muted-foreground">Attach that variable group to an app that calls it. It has the address, the key and the model&apos;s name, under the names OpenAI&apos;s libraries read.</p>
          <ChangeKey api={api} orgId={orgId} token={token} />
        </div>
        {running && <TryIt api={api} orgId={orgId} token={token} />}
      </div>
    </Section>
  )
}

function TryIt({ api, orgId, token }: { api: ApiModelApi; orgId: string; token: string }) {
  const [message, setMessage] = useState("")
  const ask = useMutation({ mutationFn: (text: string) => modelsApi.ask(orgId, api.level_id, api.service_id, text, token) })
  return (
    <div className="mt-4 space-y-3 border-t border-border/50 pt-4" data-testid="try-model">
      <form className="flex items-center gap-2" onSubmit={(e) => { e.preventDefault(); if (message.trim() && !ask.isPending) ask.mutate(message.trim()) }}>
        <input value={message} onChange={(e) => setMessage(e.target.value)} aria-label="Message to the model" placeholder="Try it with a question" maxLength={4000} className={inputCls} />
        <Button type="submit" variant="outline" className="h-9.5 shrink-0 gap-1.5" disabled={!message.trim() || ask.isPending}>
          {ask.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
          Send
        </Button>
      </form>
      {ask.isPending && <p className="text-xs text-muted-foreground">Waiting for the whole answer. A larger model can take a minute.</p>}
      {ask.isError && <p role="alert" className="text-xs text-destructive">{ask.error.message}</p>}
      {ask.data && !ask.isPending && (
        <div aria-live="polite" className="space-y-1.5 rounded-lg border border-border/60 bg-muted/20 px-4 py-3">
          <p className="whitespace-pre-wrap break-words text-sm">{ask.data.text || "It answered with nothing."}</p>
          <p className="text-[11px] text-muted-foreground">{ask.data.tokens} tokens, {ask.data.per_second.toFixed(1)} a second.{ask.data.cut && " Cut here, as a try is kept short."}</p>
        </div>
      )}
    </div>
  )
}

function ChangeKey({ api, orgId, token }: { api: ApiModelApi; orgId: string; token: string }) {
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const callers = useQuery({
    queryKey: ["model-callers", orgId, api.service_id],
    queryFn: () => modelsApi.callers(orgId, api.level_id, api.service_id, token),
    enabled: open,
    staleTime: 0,
  })
  const change = useMutation({
    mutationFn: () => modelsApi.changeKey(orgId, api.level_id, api.service_id, token),
    onSuccess: () => { for (const key of ["model", "services", "service", "deployments", "variable-groups"]) qc.invalidateQueries({ queryKey: [key, orgId] }) },
  })
  const who = change.data?.callers ?? callers.data?.callers
  const stopped = api.status === "stopped"
  const close = () => { setOpen(false); change.reset() }
  return (
    <>
      <Button size="sm" variant="outline" onClick={() => setOpen(true)}><KeyRound className="size-3.5" />Change key</Button>
      <Dialog open={open} onOpenChange={(o) => { if (!o && !change.isPending) close() }}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">{change.data ? `${api.name} has a new key` : `Change the key of ${api.name}`}{!change.data && <TermInfo id="models.key" />}</DialogTitle>
            <DialogDescription>
              {change.data
                ? stopped ? "It uses the new key when it next starts." : "It is starting again. The old key works until then."
                : stopped ? "Use this when the key may have leaked." : "Use this when the key may have leaked. The app starts again, and the old key stops working once it has."}
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-3 text-sm">
            {callers.isPending && !who && <p className="flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="size-3.5 animate-spin" />Looking for what calls it…</p>}
            {callers.isError && !who && <p role="alert" className="text-xs text-destructive">{callers.error.message}</p>}
            {who && (who.length === 0 ? <p className="text-xs text-muted-foreground">No app has its variable group.</p> : (
              <ul className="max-h-48 divide-y divide-border/50 overflow-y-auto rounded-lg border border-border" data-testid="model-callers">
                {who.map((c) => (
                  <li key={`${c.kind}-${c.level}-${c.name}`} className="flex items-center justify-between gap-3 px-3 py-2 text-xs">
                    <span className="min-w-0 truncate"><span className="font-medium text-foreground">{c.name}</span><span className="text-muted-foreground"> in {c.level}</span></span>
                    <span className={c.restarted || c.kind === "job" ? "shrink-0 text-muted-foreground" : "shrink-0 text-amber-400"}>{takes(c)}</span>
                  </li>
                ))}
              </ul>
            ))}
            <p className="text-xs text-muted-foreground">Anything else that calls it needs the new key, which is in its variable group.</p>
            {change.error && !(change.error instanceof ReauthCancelled) && <p role="alert" className="text-xs text-destructive">{change.error.message}</p>}
          </div>
          <DialogFooter>
            {change.data ? <Button onClick={close}><Check className="size-3.5" />Done</Button> : (
              <>
                <Button variant="outline" disabled={change.isPending} onClick={close}>Cancel</Button>
                <Button disabled={!who || change.isPending} onClick={() => change.mutate()}>{change.isPending && <Loader2 className="size-3.5 animate-spin" />}Change key</Button>
              </>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}

const takes = (c: ApiModelCaller) => (c.kind === "job" ? "from its next run" : c.restarted ? "started again" : "deploy it yourself")
