import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Loader2, Play } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Field, Section, inputCls } from "@/components/services/form-primitives"
import { MemoryNotes } from "@/components/services/memory-notes"
import { models as modelsApi, type ApiModel } from "@/lib/api"
import { cn } from "@/lib/utils"

/** The files the server can be started with, as the API decides it: no parts but the first, nothing that only goes along. */
function runnable(model: ApiModel) {
  return model.files.map((f) => f.path).filter((p) => {
    const name = p.split("/").pop()!.toLowerCase()
    const part = name.match(/-(\d{5})-of-\d{5}\.gguf$/)
    return name.endsWith(".gguf") && !name.startsWith("mmproj") && !name.startsWith("mtp-") && (!part || part[1] === "00001")
  })
}

const readMemory = (v: string) => `${(parseInt(v, 10) / 1024).toFixed(1).replace(/\.0$/, "")} GB`

/** Runs a chat model as an app the others call, for a model that can be. */
export function RunAsApi({ model, orgId, projectId, token }: { model: ApiModel; orgId: string; projectId: string; token: string }) {
  const qc = useQueryClient()
  const files = runnable(model)
  const [name, setName] = useState("")
  const [file, setFile] = useState("")
  const chosen = files.length === 1 ? files[0] : file
  const check = useQuery({
    queryKey: ["model-run-check", orgId, projectId, model.id, chosen, model.updated_at],
    queryFn: () => modelsApi.runCheck(orgId, projectId, model.id, chosen, token),
    enabled: !!chosen,
    retry: false,
  }).data
  const again = !!model.apis?.some((a) => a.level_id === projectId)
  const run = useMutation({
    mutationFn: () => modelsApi.run(orgId, projectId, model.id, { name: name.trim() || undefined, file: chosen }, token),
    onSuccess: () => {
      setName("")
      for (const key of [["models", orgId, projectId], ["model", orgId], ["services", orgId, projectId], ["project", orgId, projectId], ["variable-groups", orgId, projectId]]) qc.invalidateQueries({ queryKey: key })
    },
  })
  if (files.length === 0) return null

  return (
    <Section title={again ? "Run another" : "Run as an API"} subtitle="Meshploy makes an app that answers with this model, the way OpenAI's API does. Only apps in your cluster can reach it, and they need its key.">
      <div className="space-y-3" data-testid="run-as-api">
        <div className={cn("grid items-end gap-3", files.length > 1 ? "sm:grid-cols-[1fr_1fr_auto]" : "sm:grid-cols-[1fr_auto]")}>
          {files.length > 1 && (
            <Field label="File" required>
              <Select value={file} onValueChange={(v) => setFile(v ?? "")}>
                <SelectTrigger className="w-full" aria-label="File"><SelectValue placeholder="Select a file…">{file || undefined}</SelectValue></SelectTrigger>
                <SelectContent>{files.map((f) => <SelectItem key={f} value={f}>{f}</SelectItem>)}</SelectContent>
              </Select>
            </Field>
          )}
          <Field label="App name">
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder={`${model.name}-api`} maxLength={63} className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
          </Field>
          <Button className="h-9.5 gap-1.5" disabled={!chosen || run.isPending} onClick={() => run.mutate()}>
            {run.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
            Run as an API
          </Button>
        </div>
        {check && <p className="text-xs text-muted-foreground">It is given {readMemory(check.memory_request)} of memory, and can use up to {readMemory(check.memory_limit)}.</p>}
        <MemoryNotes notes={check?.notes ?? []} />
        {run.isError && <p role="alert" className="text-xs text-destructive">{(run.error as Error).message}</p>}
      </div>
    </Section>
  )
}
