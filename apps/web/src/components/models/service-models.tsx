import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Loader2, Plus } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Section, inputCls } from "@/components/services/form-primitives"
import { models as modelsApi } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { cn } from "@/lib/utils"

/**
 * The models an app reads. Unlike a volume or a config file, a change here
 * waits for the next deploy: the files may have to be downloaded first.
 */
export function ServiceModels({ projectId, serviceId }: { projectId: string; serviceId: string }) {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const qc = useQueryClient()
  const [selected, setSelected] = useState("")
  const [path, setPath] = useState("")

  const mine = useQuery({ queryKey: ["service-models", orgId, projectId, serviceId], queryFn: () => modelsApi.forService(orgId, projectId, serviceId, token), enabled: !!orgId })
  const all = useQuery({ queryKey: ["models", orgId, projectId], queryFn: () => modelsApi.list(orgId, projectId, token), enabled: !!orgId })
  const attached = mine.data?.models ?? []
  const deployed = mine.data?.deployed ?? []
  const available = (all.data?.models ?? []).filter((m) => !attached.some((a) => a.model_id === m.id))
  const chosen = available.find((m) => m.id === selected)

  const same = attached.length === deployed.length && attached.every((a) => deployed.some((d) => d.name === a.name && d.path === a.mount_path && (d.revision ?? "") === a.revision))

  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["service-models", orgId, projectId, serviceId] })
    qc.invalidateQueries({ queryKey: ["models", orgId, projectId] })
    // The model's own page lists the services using it.
    qc.invalidateQueries({ queryKey: ["model", orgId] })
  }
  const attach = useMutation({
    mutationFn: () => modelsApi.attach(orgId, projectId, serviceId, selected, path.trim(), token),
    onSuccess: () => { setSelected(""); setPath(""); refresh() },
  })
  const detach = useMutation({ mutationFn: (id: string) => modelsApi.detach(orgId, projectId, serviceId, id, token), onSuccess: refresh })

  return (
    <Section title="Models" subtitle="Model files your app reads from a folder. The next deploy downloads them before it starts the app.">
      {mine.isLoading ? (
        <div className="flex items-center gap-2 py-2 text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin" /><span className="text-xs">Loading…</span></div>
      ) : (
        <div className="space-y-2" data-testid="service-models">
          {attached.length > 0 && (
            <div className="divide-y divide-border/40 overflow-hidden rounded-lg border border-border/60">
              {attached.map((m) => (
                <div key={m.model_id} className="flex items-center gap-3 px-3 py-2">
                  <Link to="/projects/$id/models/$modelId" params={{ id: projectId, modelId: m.model_id }} className="group min-w-0 flex-1">
                    <span className="text-xs font-medium text-foreground group-hover:underline">{m.name}</span>
                    <code className="block truncate font-mono text-[11px] text-muted-foreground/60">{m.mount_path}</code>
                  </Link>
                  <button type="button" onClick={() => detach.mutate(m.model_id)} disabled={detach.isPending} aria-label={`Detach ${m.name}`} className="text-[11px] text-muted-foreground transition-colors hover:text-destructive disabled:opacity-40">
                    {detach.isPending && detach.variables === m.model_id ? "Detaching…" : "Detach"}
                  </button>
                </div>
              ))}
            </div>
          )}
          {!same && <p className="text-xs text-amber-400">Deploy the service for this to take effect.</p>}
          {all.data && all.data.models.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              No models in this project yet. <Link to="/projects/$id/new" params={{ id: projectId }} search={{ type: "model" }} className="text-foreground underline underline-offset-2">Add one</Link>
            </p>
          ) : (
            <div className="flex flex-wrap gap-2">
              <Select value={selected} onValueChange={(v) => setSelected(v ?? "")}>
                <SelectTrigger aria-label="Model" className="h-8 min-w-40 flex-1 border-border/60 bg-muted/20 text-xs">
                  <SelectValue placeholder={available.length ? "Select a model…" : "Every model is attached"}>{chosen?.name}</SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {available.map((m) => <SelectItem key={m.id} value={m.id}>{m.name}{m.inherited ? ` (from ${m.level_name})` : ""}</SelectItem>)}
                </SelectContent>
              </Select>
              {chosen && <input aria-label="Folder" value={path} onChange={(e) => setPath(e.target.value)} placeholder={`/models/${chosen.name}`} className={cn(inputCls, "h-8 min-w-40 flex-1 font-mono text-xs")} spellCheck={false} />}
              <Button size="sm" className="h-9.5 shrink-0 gap-1.5" onClick={() => attach.mutate()} disabled={!chosen || attach.isPending}>
                {attach.isPending ? <Loader2 className="h-3 w-3 animate-spin" /> : <Plus className="h-3 w-3" />}
                Attach
              </Button>
            </div>
          )}
          {(attach.isError || detach.isError) && <p role="alert" className="text-xs text-destructive">{((attach.error ?? detach.error) as Error).message}</p>}
        </div>
      )}
    </Section>
  )
}
