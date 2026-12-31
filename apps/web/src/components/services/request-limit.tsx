import { useEffect } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { useConfigDraft, useConfigSave } from "@/components/layout/config-draft"
import { Field, Section, inputCls } from "@/components/services/form-primitives"
import { Switch } from "@/components/ui/switch"
import { services as servicesApi, type ApiService } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

const fromService = (s: ApiService) => ({
  on: !!s.max_concurrent,
  atOnce: s.max_concurrent || 4,
  waiting: s.max_concurrent ? (s.max_waiting ?? 0) : 20,
  wait: s.max_wait_secs || 30,
})

/** How many requests an app takes at once, for work that is heavy on memory or CPU. */
export function RequestLimitSection({ service, orgId, projectId }: { service: ApiService; orgId: string; projectId: string }) {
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
        ? { max_concurrent: form.atOnce, max_waiting: form.waiting, max_wait_secs: form.wait }
        : { max_concurrent: 0 }, token),
    onSuccess: (updated) => qc.setQueryData(["service", orgId, projectId, service.id], updated),
  })
  useConfigSave("Request limit", draft, () => save.mutateAsync())

  return (
    <Section title="Request limit" subtitle="Send the app only as many requests as it can work on at once. For heavy work, such as running a model.">
      <label className="flex items-center justify-between gap-4">
        <span className="text-sm">Limit requests</span>
        <Switch checked={form.on} onCheckedChange={(on) => patch({ on })} aria-label="Request limit" />
      </label>
      {form.on && (
        <div className="space-y-4" data-testid="request-limit">
          <div className="grid gap-4 sm:grid-cols-3">
            <Field label="At once">
              <input type="number" min={1} max={10000} value={form.atOnce || ""} onChange={(e) => patch({ atOnce: Number(e.target.value) })} className={inputCls} />
              <p className="text-[11px] text-muted-foreground/70">{(service.replicas ?? 1) > 1 ? `Across all ${service.replicas} replicas` : "Answered at the same time"}</p>
            </Field>
            <Field label="May wait">
              <input type="number" min={0} max={10000} value={form.waiting} onChange={(e) => patch({ waiting: Number(e.target.value) })} className={inputCls} />
              <p className="text-[11px] text-muted-foreground/70">The rest are told it is busy</p>
            </Field>
            <Field label="For up to (seconds)">
              <input type="number" min={1} max={300} value={form.wait || ""} disabled={form.waiting === 0} onChange={(e) => patch({ wait: Number(e.target.value) })} className={inputCls} />
            </Field>
          </div>
          <p className="text-xs text-muted-foreground">
            It works on requests that come through a route, and takes effect without a deploy. Services that call this one by its name inside the cluster are not counted.
          </p>
        </div>
      )}
      {save.isError && <p role="alert" className="text-xs text-destructive">{(save.error as Error).message}</p>}
    </Section>
  )
}
