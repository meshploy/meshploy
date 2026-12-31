import { createFileRoute, Link, useParams } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { Brain, Loader2, Plus } from "lucide-react"
import { ResourceSearch } from "@/components/layout/resource-search"
import { useResourceSearch } from "@/components/layout/use-resource-search"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { CopyStatus } from "@/components/models/model-copy-status"
import { downloading, modelOrigin } from "@/components/models/model-copy"
import { ModelTokensDialog } from "@/components/models/model-tokens"
import { StackPill } from "@/components/stacks/stack-pill"
import { useStackNames } from "@/components/stacks/use-stack-names"
import { HelpButton } from "@/help/help-button"
import { models as modelsApi, type ApiModel } from "@/lib/api"
import { livePoll } from "@/lib/live-poll"
import { formatBytes } from "@/lib/utils"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

export const Route = createFileRoute("/_app/projects/$id/models/")({ component: ModelsPage })

/** The copy worth showing in a list: one that is moving or failed, else a ready one. */
function headline(m: ApiModel) {
  const now = m.copies.filter((c) => !c.outdated)
  return now.find((c) => c.status === "downloading") ?? now.find((c) => c.status === "failed") ?? now[0]
}

function ModelsPage() {
  const { search, setSearch, matches } = useResourceSearch()
  const { id: projectId } = useParams({ from: "/_app/projects/$id/models/" })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const stackNames = useStackNames(orgId, projectId)
  const { data, isLoading, isError, error, refetch } = useQuery({
    queryKey: ["models", orgId, projectId],
    queryFn: () => modelsApi.list(orgId!, projectId, token),
    enabled: !!orgId,
    refetchInterval: livePoll<{ models: ApiModel[] }>((d) => downloading(d.models)),
  })
  const list = data?.models ?? []
  const add = <Link to="/projects/$id/new" params={{ id: projectId }} search={{ type: "model" }} />

  return (
    <div className="console-page space-y-4 p-6">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h1 className="flex items-center gap-2" aria-labelledby="page-title"><span id="page-title">Models</span><HelpButton topic="models" label="How models work" /></h1>
          <p className="mt-0.5 text-xs text-muted-foreground">Model files your apps read, downloaded once to the machine they run on and checked.</p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
        {orgId && <ModelTokensDialog orgId={orgId} projectId={projectId} />}
        <Button size="sm" className="shrink-0 gap-1.5" render={add}><Plus className="h-3.5 w-3.5" />New model</Button>
        </div>
      </div>

      {isError && <div role="alert" className="flex flex-wrap items-center gap-3 rounded-xl border border-destructive/40 p-4"><p className="text-sm text-destructive">{error.message}</p><Button variant="outline" onClick={() => refetch()}>Try again</Button></div>}
      <ResourceSearch value={search} onChange={setSearch} count={list.length} label="models" empty={list.length > 0 && !list.some(matches)} />
      {isLoading ? (
        <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
      ) : isError ? null : list.length === 0 ? (
        <div className="flex flex-col items-center justify-center gap-3 py-20 text-center">
          <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-muted/50"><Brain className="h-5 w-5 text-muted-foreground/60" /></div>
          <div>
            <p className="text-sm font-medium text-foreground">No models yet</p>
            <p className="mt-1 max-w-xs text-xs text-muted-foreground">Add one from Hugging Face or a web address, then attach it to an app from its Configuration tab.</p>
          </div>
          <Button size="sm" variant="outline" className="gap-1.5" render={add}><Plus className="h-3.5 w-3.5" />New model</Button>
        </div>
      ) : (
        <div className="console-record-list divide-y divide-border/40 overflow-hidden rounded-xl border border-border">
          {list.filter(matches).map((m) => {
            const copy = headline(m)
            return (
              <Link key={m.id} to="/projects/$id/models/$modelId" params={{ id: projectId, modelId: m.id }} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 transition-colors hover:bg-muted/20">
                <Brain className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="text-sm font-medium text-foreground">{m.name}</span>
                    {m.inherited && <Badge variant="outline" className="h-4 px-1.5 py-0 text-[11px]">from {m.level_name}</Badge>}
                    <StackPill stackId={m.stack_id} stackNames={stackNames} orgId={orgId} projectId={projectId} />
                  </div>
                  <code className="block truncate font-mono text-[11px] text-muted-foreground/60">{modelOrigin(m)}</code>
                </div>
                {m.services.length > 0 && (
                  <Badge variant="secondary" className="h-4 shrink-0 px-1.5 py-0 text-[11px]">{m.services.length === 1 ? m.services[0].service_name : `${m.services.length} services`}</Badge>
                )}
                {copy ? <CopyStatus copy={copy} /> : <span className="shrink-0 text-xs text-muted-foreground">Not downloaded yet</span>}
                <span className="w-16 shrink-0 text-right text-[11px] tabular-nums text-muted-foreground/60">{m.size_bytes ? formatBytes(m.size_bytes) : ""}</span>
              </Link>
            )
          })}
        </div>
      )}
    </div>
  )
}
