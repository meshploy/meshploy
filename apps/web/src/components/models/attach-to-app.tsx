import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Loader2, Plus } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { inputCls } from "@/components/services/form-primitives"
import { models as modelsApi, services as servicesApi, type ApiModel } from "@/lib/api"
import { cn } from "@/lib/utils"

/** Attaches a model to an app of this level, from the model's own page. */
export function AttachToApp({ model, orgId, projectId, token }: { model: ApiModel; orgId: string; projectId: string; token: string }) {
  const qc = useQueryClient()
  const [selected, setSelected] = useState("")
  const [path, setPath] = useState("")
  const { data: services } = useQuery({ queryKey: ["services", orgId, projectId], queryFn: () => servicesApi.list(orgId, projectId, token) })
  const apps = (services ?? []).filter((s) => s.type === "application" && (!s.can || s.can.includes("update")))
  const available = apps.filter((s) => !model.services.some((u) => u.service_id === s.id))
  const chosen = available.find((s) => s.id === selected)
  const attach = useMutation({
    mutationFn: (app: { id: string; name: string }) => modelsApi.attach(orgId, projectId, app.id, model.id, path.trim(), token),
    onSuccess: (_, app) => {
      setSelected("")
      setPath("")
      qc.invalidateQueries({ queryKey: ["service-models", orgId, projectId, app.id] })
      qc.invalidateQueries({ queryKey: ["models", orgId, projectId] })
      qc.invalidateQueries({ queryKey: ["model", orgId] })
    },
  })
  if (!services) return null
  return (
    <div className="space-y-2" data-testid="attach-to-app">
      {attach.isSuccess && (
        <p role="status" className="text-xs text-amber-400">
          Attached. <Link to="/projects/$id/services/$serviceId" params={{ id: projectId, serviceId: attach.variables.id }} className="underline underline-offset-2">Deploy {attach.variables.name}</Link> for it to get the files.
        </p>
      )}
      {available.length > 0 ? (
        <>
          <div className="flex gap-2">
            {/* It also clears itself, once the app attached leaves the list: what was said of it stays. */}
            <Select value={selected} onValueChange={(v) => { if (v) attach.reset(); setSelected(v ?? "") }}>
              <SelectTrigger aria-label="App" className="h-8 min-w-0 flex-1 border-border/60 bg-muted/20 text-xs"><SelectValue placeholder="Select an app…">{chosen?.name}</SelectValue></SelectTrigger>
              <SelectContent>{available.map((s) => <SelectItem key={s.id} value={s.id}>{s.name}</SelectItem>)}</SelectContent>
            </Select>
            <Button size="sm" className="h-9.5 shrink-0 gap-1.5" disabled={!chosen || attach.isPending} onClick={() => chosen && attach.mutate({ id: chosen.id, name: chosen.name })}>
              {attach.isPending ? <Loader2 className="h-3 w-3 animate-spin" /> : <Plus className="h-3 w-3" />}
              Attach
            </Button>
          </div>
          {chosen && <input aria-label="Folder" value={path} onChange={(e) => setPath(e.target.value)} placeholder={`/models/${model.name}`} className={cn(inputCls, "h-8 font-mono text-xs")} spellCheck={false} />}
        </>
      ) : apps.length === 0 && <p className="text-xs text-muted-foreground">There is no app here to attach it to yet.</p>}
      {attach.isError && <p role="alert" className="text-xs text-destructive">{(attach.error as Error).message}</p>}
    </div>
  )
}
