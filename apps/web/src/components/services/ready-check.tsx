import { useEffect } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { useConfigDraft, useConfigSave } from "@/components/layout/config-draft"
import { Field, Section, inputCls } from "@/components/services/form-primitives"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { services as servicesApi, type ApiService } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { cn } from "@/lib/utils"

const fromService = (s: ApiService) => ({
  on: !!s.ready_path,
  path: s.ready_path || "/ready",
  port: s.ready_port ?? 0,
  start: s.ready_start_secs || 60,
  live: s.live_path ?? "",
})

/** Asks an app over HTTP whether it is ready, before it gets any requests. */
export function ReadyCheckSection({ service, orgId, projectId }: { service: ApiService; orgId: string; projectId: string }) {
  const token = useAuthStore((s) => s.token)!
  const qc = useQueryClient()
  const draft = useConfigDraft(fromService(service))
  const { value: form, setValue } = draft
  const patch = (p: Partial<typeof form>) => setValue((f) => ({ ...f, ...p }))
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { draft.sync(fromService(service)) }, [service])

  const save = useMutation({
    mutationFn: () =>
      servicesApi.update(orgId, projectId, service.id, form.on
        ? { ready_path: form.path.trim(), ready_port: form.port, ready_start_secs: form.start, live_path: form.live.trim() }
        : { ready_path: "" }, token),
    onSuccess: (updated) => qc.setQueryData(["service", orgId, projectId, service.id], updated),
  })
  useConfigSave("Ready check", draft, () => save.mutateAsync())

  const ports = service.ports ?? []
  const portLabel = (port: number) => (port === 0 ? "Primary port" : String(port))
  const badPath = form.on && !/^\/\S*$/.test(form.path.trim())
  const badLive = form.on && form.live.trim() !== "" && !/^\/\S*$/.test(form.live.trim())

  return (
    <Section title="Ready check" subtitle="Ask the app over HTTP whether it is ready before it gets requests. For apps that take a while to start, such as one that loads a model.">
      <label className="flex items-center justify-between gap-4">
        <span className="text-sm">Wait until the app says it is ready</span>
        <Switch checked={form.on} onCheckedChange={(on) => patch({ on })} aria-label="Ready check" />
      </label>
      {form.on && (
        <div className="space-y-4" data-testid="ready-check">
          <div className="grid gap-4 sm:grid-cols-3">
            <Field label="Path">
              <input value={form.path} onChange={(e) => patch({ path: e.target.value })} spellCheck={false} className={cn(inputCls, "font-mono text-xs")} />
              <p className="text-[11px] text-muted-foreground/70">{badPath ? "Start it with a slash, such as /ready" : "Any 2xx or 3xx answer means ready"}</p>
            </Field>
            <Field label="Port">
              <Select value={String(form.port)} onValueChange={(v) => patch({ port: Number(v ?? 0) })}>
                <SelectTrigger aria-label="Port" className="h-9 w-full text-xs"><SelectValue>{portLabel(form.port)}</SelectValue></SelectTrigger>
                <SelectContent>
                  {[...new Set([0, ...ports.map((p) => p.port), form.port])].map((p) => <SelectItem key={p} value={String(p)}>{portLabel(p)}</SelectItem>)}
                </SelectContent>
              </Select>
            </Field>
            <Field label="May take up to (seconds)">
              <input type="number" min={5} max={3600} value={form.start || ""} onChange={(e) => patch({ start: Number(e.target.value) })} className={inputCls} />
              <p className="text-[11px] text-muted-foreground/70">{"Counts from when it starts"}</p>
            </Field>
          </div>
          <Field label="Restart when this path stops answering">
            <input value={form.live} onChange={(e) => patch({ live: e.target.value })} placeholder="Never" spellCheck={false} className={cn(inputCls, "font-mono text-xs")} />
            <p className="text-[11px] text-muted-foreground/70">{badLive ? "Start it with a slash, such as /live" : "Leave it empty unless the app can get stuck. A busy app that answers slowly would be restarted too."}</p>
            </Field>
          <p className="text-xs text-muted-foreground">
            The next deploy keeps the running version until the new one is ready{service.stack_id ? ". Other services in the stack do not find it by name before that either" : ""}. An app that is not ready in time is restarted, and the deploy fails.
          </p>
        </div>
      )}
      {save.isError && <p role="alert" className="text-xs text-destructive">{(save.error as Error).message}</p>}
    </Section>
  )
}
