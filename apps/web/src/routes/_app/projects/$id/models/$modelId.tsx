import { useState } from "react"
import { createFileRoute, Link, useNavigate, useParams } from "@tanstack/react-router"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Box, Brain, Download, HardDrive, Loader2, RotateCw, ShieldCheck, Trash2 } from "lucide-react"
import { DetailPageHeader } from "@/components/layout/detail-page-header"
import { MetricTile, ResourceFact, ResourcePanel } from "@/components/layout/resource-workbench"
import { AttachToApp } from "@/components/models/attach-to-app"
import { CopyStatus } from "@/components/models/model-copy-status"
import { modelOrigin } from "@/components/models/model-copy"
import { ModelFields } from "@/components/models/model-fields"
import { modelBody, newModelDraft } from "@/components/models/model-draft"
import { RunAsApi } from "@/components/models/run-as-api"
import { RunningApi } from "@/components/models/running-api"
import { Section } from "@/components/services/form-primitives"
import { StackPill } from "@/components/stacks/stack-pill"
import { useStackNames } from "@/components/stacks/use-stack-names"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { models as modelsApi, nodeLabel, nodes as nodesApi, schedulableNodes, type ApiModel, type ApiModelFile } from "@/lib/api"
import { livePoll } from "@/lib/live-poll"
import { formatBytes, formatRelativeTime } from "@/lib/utils"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

export const Route = createFileRoute("/_app/projects/$id/models/$modelId")({ component: ModelPage })

const checkedAgainst: Record<ApiModelFile["checked_against"], string> = {
  "": "Checked at the first download",
  publisher: "Matches Hugging Face's checksum",
  given: "Matches the checksum you gave",
  first_download: "Matches the first download",
}

function Where({ model, orgId, projectId, token }: { model: ApiModel; orgId: string; projectId: string; token: string }) {
  const qc = useQueryClient()
  const [node, setNode] = useState("")
  const { data: nodes = [] } = useQuery({ queryKey: ["nodes", orgId], queryFn: () => nodesApi.list(orgId, token) })
  const able = schedulableNodes(nodes)
  const label = (id: string) => { const n = able.find((x) => x.id === id); return n && nodeLabel(n) }
  const refresh = () => qc.invalidateQueries({ queryKey: ["model", orgId, projectId, model.id] })
  const download = useMutation({ mutationFn: (id: string) => modelsApi.download(orgId, projectId, model.id, id, token), onSuccess: () => { setNode(""); refresh() } })
  const check = useMutation({ mutationFn: () => modelsApi.check(orgId, projectId, model.id, token), onSuccess: refresh })
  const ready = model.copies.some((c) => c.status === "ready" && !c.outdated)

  return (
    <Section
      title="Where it is"
      subtitle="Each machine that runs an app with this model keeps its own copy. One nothing has used for a week is removed, and downloaded again when it is needed."
      action={ready && !model.inherited && (
        <Button size="sm" variant="outline" className="gap-1.5" disabled={check.isPending} onClick={() => check.mutate()}>
          {check.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ShieldCheck className="h-3.5 w-3.5" />}
          Check files
        </Button>
      )}
    >
      {model.copies.length > 0 ? (
        <div className="divide-y divide-border/40 overflow-hidden rounded-lg border border-border/60" data-testid="model-copies">
          {model.copies.map((c) => (
            <div key={c.id} className="space-y-1.5 px-4 py-2.5">
              <div className="flex flex-wrap items-center gap-3">
                <HardDrive className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
                <span className="min-w-0 flex-1 truncate text-sm">{c.node_name}{c.level_name && <span className="text-muted-foreground"> for {c.level_name}</span>}</span>
                <CopyStatus copy={c} />
                {c.status === "failed" && c.level_id === projectId && !c.outdated && (
                  <Button size="sm" variant="ghost" className="h-6 gap-1.5 px-2 text-[11px]" disabled={download.isPending} onClick={() => download.mutate(c.node_id)}><RotateCw className="h-3 w-3" />Try again</Button>
                )}
              </div>
              {c.message && <p className={c.status === "failed" ? "text-xs text-destructive" : "text-xs text-amber-400"}>{c.message}</p>}
            </div>
          ))}
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">Not downloaded yet. The first deploy that needs it does that, or you can do it now.</p>
      )}
      <div className="flex items-center gap-2 pt-1">
        <Select value={node} onValueChange={(v) => setNode(v ?? "")}>
          <SelectTrigger aria-label="Machine" className="h-8 flex-1 text-xs"><SelectValue placeholder="The machine with the most memory free">{label(node)}</SelectValue></SelectTrigger>
          <SelectContent>{able.map((n) => <SelectItem key={n.id} value={n.id}>{nodeLabel(n)}</SelectItem>)}</SelectContent>
        </Select>
        <Button size="sm" className="h-9.5 gap-1.5" disabled={download.isPending} onClick={() => download.mutate(node)}>
          {download.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
          Download now
        </Button>
      </div>
      {(download.isError || check.isError) && <p role="alert" className="text-xs text-destructive">{((download.error ?? check.error) as Error).message}</p>}
    </Section>
  )
}

function Files({ model, orgId, projectId, token }: { model: ApiModel; orgId: string; projectId: string; token: string }) {
  const qc = useQueryClient()
  const [draft, setDraft] = useState<ReturnType<typeof newModelDraft> | null>(null)
  const body = draft && modelBody(draft)
  const save = useMutation({
    mutationFn: () => modelsApi.update(orgId, projectId, model.id, body!, token),
    onSuccess: () => {
      setDraft(null)
      qc.invalidateQueries({ queryKey: ["model", orgId, projectId, model.id] })
      qc.invalidateQueries({ queryKey: ["models", orgId, projectId] })
    },
  })
  if (draft)
    return (
      <div className="space-y-6">
        <ModelFields draft={draft} onChange={setDraft} orgId={orgId} projectId={projectId} token={token} editing />
        {model.services.length > 0 && <p className="text-xs text-amber-400">Apps using this model keep the files they have until their next deploy.</p>}
        {save.isError && <p role="alert" className="text-xs text-destructive">{(save.error as Error).message}</p>}
        <div className="flex gap-2">
          <Button size="sm" disabled={!body || save.isPending} onClick={() => save.mutate()} className="gap-1.5">{save.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Save model</Button>
          <Button size="sm" variant="outline" onClick={() => setDraft(null)}>Cancel</Button>
        </div>
      </div>
    )
  return (
    <Section title="Files" action={!model.inherited && <Button size="sm" variant="outline" onClick={() => setDraft(newModelDraft(model))}>Change</Button>}>
      <div className="divide-y divide-border/40 overflow-hidden rounded-lg border border-border/60">
        {model.files.map((f) => (
          <div key={f.path} className="space-y-0.5 px-4 py-2.5">
            <div className="flex items-center gap-3">
              <span className="min-w-0 flex-1 truncate font-mono text-xs">{f.path}</span>
              <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{f.size_bytes ? formatBytes(f.size_bytes) : "Size not known yet"}</span>
            </div>
            {f.runs_code && <p className="text-[11px] text-amber-400">Can run code that was put in it when your app loads it</p>}
            <p className="truncate text-[11px] text-muted-foreground/70" title={f.sha256}>{checkedAgainst[f.checked_against]}{f.sha256 && <>. <code className="font-mono">{f.sha256.slice(0, 16)}…</code></>}</p>
          </div>
        ))}
      </div>
    </Section>
  )
}

function ModelPage() {
  const { id: projectId, modelId } = useParams({ from: "/_app/projects/$id/models/$modelId" })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const navigate = useNavigate()
  const qc = useQueryClient()
  const stackNames = useStackNames(orgId, projectId)
  const [deleting, setDeleting] = useState(false)
  const { data: model, isLoading, error } = useQuery({
    queryKey: ["model", orgId, projectId, modelId],
    queryFn: () => modelsApi.get(orgId, projectId, modelId, token),
    enabled: !!orgId,
    refetchInterval: livePoll<ApiModel>((m) => m.copies.some((c) => c.status === "downloading") || !!m.apis?.some((a) => !["running", "stopped", "failed"].includes(a.status))),
  })
  const remove = useMutation({
    mutationFn: () => modelsApi.delete(orgId, projectId, modelId, token),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["models", orgId, projectId] })
      navigate({ to: "/projects/$id/models", params: { id: projectId } })
    },
  })

  if (isLoading) return <div className="flex items-center justify-center gap-2 py-24 text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" /><span className="text-sm">Loading…</span></div>
  if (!model) return <div className="console-page p-6 text-sm text-muted-foreground">{error?.message ?? "Model not found."}</div>

  const ready = model.copies.filter((c) => c.status === "ready" && !c.outdated)
  const elsewhere = model.services_elsewhere ?? 0
  const used = model.services.length + elsewhere
  return (
    <div className="flex min-h-full flex-col pb-12">
      <DetailPageHeader
        backTo="/projects/$id/models" backLabel="Back to models" backParams={{ id: projectId }}
        icon={<Brain className="h-4 w-4 text-muted-foreground" />} name={model.name}
        badge={<StackPill stackId={model.stack_id} stackNames={stackNames} orgId={orgId} projectId={projectId} />}
        subtitle={modelOrigin(model)}
      />
      <div className="console-page space-y-6">
        {model.inherited && <p className="rounded-lg border border-border/60 bg-muted/20 px-4 py-3 text-xs text-muted-foreground">This model belongs to {model.level_name}. Apps here can use it. Change it there.</p>}
        <div className="resource-metrics">
          <MetricTile icon={Brain} label="Size" value={<span className="text-xl">{model.size_bytes ? formatBytes(model.size_bytes) : "Not known yet"}</span>} detail={`${model.files.length} ${model.files.length === 1 ? "file" : "files"}`} />
          <MetricTile icon={Box} label="Used by" value={used} unit={used === 1 ? "service" : "services"} detail="Read-only, from its folder" />
          <MetricTile icon={HardDrive} label="Ready on" value={ready.length} unit={ready.length === 1 ? "machine" : "machines"} detail="Downloaded and checked" />
        </div>
        <div className="resource-overview-columns">
          <div className="min-w-0 space-y-6">
            {model.apis?.map((api) => <RunningApi key={api.service_id} api={api} orgId={orgId} token={token} />)}
            <RunAsApi key={`run-${model.id}`} model={model} orgId={orgId} projectId={projectId} token={token} />
            <Where model={model} orgId={orgId} projectId={projectId} token={token} />
            <Files model={model} orgId={orgId} projectId={projectId} token={token} />
          </div>
          <aside className="min-w-0 space-y-6">
            <ResourcePanel title="Source">
              {model.source === "huggingface" ? (
                <>
                  <ResourceFact label="Repository"><a href={`https://huggingface.co/${model.repo}/tree/${model.revision}`} target="_blank" rel="noreferrer" className="underline underline-offset-2">{model.repo}</a></ResourceFact>
                  <ResourceFact label="Commit"><code title={model.revision}>{model.revision.slice(0, 12)}</code></ResourceFact>
                  <ResourceFact label="License">{model.license || "Not stated"}</ResourceFact>
                </>
              ) : <ResourceFact label="From">Web addresses</ResourceFact>}
              <ResourceFact label="Changed">{formatRelativeTime(new Date(model.updated_at))}</ResourceFact>
            </ResourcePanel>
            <Section title="Used by" subtitle="An app finds the files in a folder it can read but not change.">
              {model.services.length === 0 ? <p className="text-xs text-muted-foreground">No service uses it yet.</p> : (
                <div className="divide-y divide-border/40 overflow-hidden rounded-lg border border-border/60">
                  {model.services.map((s) => (
                    <Link key={s.service_id} to="/projects/$id/services/$serviceId/config" params={{ id: s.level_id, serviceId: s.service_id }} className="flex items-center gap-3 px-4 py-2.5 hover:bg-muted/20">
                      <Box className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
                      <span className="min-w-0 flex-1"><span className="block truncate text-sm">{s.service_name}{s.level_name && <span className="text-muted-foreground"> in {s.level_name}</span>}</span><code className="block truncate font-mono text-[11px] text-muted-foreground/60">{s.mount_path}</code></span>
                    </Link>
                  ))}
                </div>
              )}
              {elsewhere > 0 && <p className="text-xs text-muted-foreground">{elsewhere} more {elsewhere === 1 ? "uses" : "use"} it in an environment you cannot see.</p>}
              <AttachToApp key={model.id} model={model} orgId={orgId} projectId={projectId} token={token} />
            </Section>
          </aside>
        </div>
        {!model.inherited && (
          <Section title="Danger zone">
            <div className="flex items-center justify-between gap-4 rounded-lg border border-destructive/20 bg-destructive/5 px-4 py-3">
              <div className="min-w-0">
                <p className="text-sm text-foreground">Delete this model</p>
                <p className="mt-0.5 text-xs text-muted-foreground">{used > 0 ? "Detach it from every service first." : "Its files are removed from every machine."}</p>
              </div>
              <Button size="sm" variant="destructive" className="shrink-0 gap-1.5" disabled={used > 0} onClick={() => setDeleting(true)}><Trash2 className="h-3.5 w-3.5" />Delete</Button>
            </div>
          </Section>
        )}
      </div>
      <Dialog open={deleting} onOpenChange={setDeleting}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete {model.name}?</DialogTitle>
            <DialogDescription>Its files are removed from every machine. You can add it again later if its source still has it.</DialogDescription>
          </DialogHeader>
          {remove.isError && <p className="text-xs text-destructive">{(remove.error as Error).message}</p>}
          <DialogFooter>
            <Button variant="outline" size="sm" onClick={() => setDeleting(false)}>Cancel</Button>
            <Button variant="destructive" size="sm" className="gap-1.5" disabled={remove.isPending} onClick={() => remove.mutate()}>{remove.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}Delete</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
