import { useState } from "react"
import { useMutation } from "@tanstack/react-query"
import { Loader2, Plus, Search, Trash2, TriangleAlert } from "lucide-react"
import { Button } from "@/components/ui/button"
import { SegmentedControl } from "@/components/ui/segmented-control"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Field, Section, inputCls } from "@/components/services/form-primitives"
import { models as modelsApi } from "@/lib/api"
import { cn, formatBytes } from "@/lib/utils"
import { ModelPicker } from "./model-picker"
import type { ModelPick } from "./model-picks"
import { ModelTokensDialog } from "./model-tokens"
import { useModelTokens } from "@/components/models/use-model-tokens"
import { type UrlFile, emptyFile, type ModelDraft, canRunCode } from "@/components/models/model-draft"

/** The last part of an address, as a file's name to start from. */
function nameFrom(url: string) {
  try {
    return decodeURIComponent(new URL(url).pathname.split("/").pop() ?? "")
  } catch {
    return ""
  }
}

export function RunsCode({ files }: { files: string[] }) {
  return (
    <div role="note" className="flex items-start gap-3 rounded-md border border-amber-500/30 bg-amber-500/5 px-3 py-2.5" data-testid="runs-code">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-amber-400" />
      <div className="min-w-0 text-xs">
        <p className="text-sm font-medium text-amber-300">{files.length === 1 ? "This file can run code" : "These files can run code"}</p>
        <p className="mt-0.5 text-muted-foreground">
          <span className="break-all font-mono">{files.slice(0, 3).join(", ")}{files.length > 3 && ` and ${files.length - 3} more`}</span>. Code put in {files.length === 1 ? "it" : "them"} runs when your app loads {files.length === 1 ? "it" : "them"}. Choose a safetensors, ONNX or GGUF file if there is one, or use {files.length === 1 ? "it" : "them"} only if you trust who published {files.length === 1 ? "it" : "them"}.
        </p>
      </div>
    </div>
  )
}

export function ModelFields({ draft, onChange, orgId, projectId, token, editing }: {
  draft: ModelDraft
  onChange: (d: ModelDraft) => void
  orgId: string
  projectId: string
  token: string
  editing?: boolean
}) {
  const patch = (p: Partial<ModelDraft>) => onChange({ ...draft, ...p })
  const [filter, setFilter] = useState("")
  const saved = useModelTokens(orgId, projectId).data?.tokens ?? []
  const lookup = useMutation({
    // A pick is a public repository, read as it is now and without a token.
    mutationFn: (pick?: ModelPick) => modelsApi.lookup(orgId, projectId, pick ? { repo: pick.repo } : { repo: draft.repo.trim(), revision: draft.revision.trim() || undefined, credential_id: draft.credential || undefined }, token),
    onSuccess: (found, pick) => {
      const paths = found.files.map((f) => f.path)
      const suggested = pick?.name ?? (found.repo.split("/").pop() ?? "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 63)
      patch({
        repo: found.repo, found, suggested,
        chosen: (pick ? pick.files.map((f) => f[0]) : draft.chosen).filter((p) => paths.includes(p)),
        ...(pick ? { revision: "", credential: "" } : {}),
        name: draft.name === "" || draft.name === draft.suggested ? suggested : draft.name,
      })
    },
  })
  const shown = draft.found?.files.filter((f) => f.path.toLowerCase().includes(filter.trim().toLowerCase())) ?? []
  const chosenSize = draft.found?.files.filter((f) => draft.chosen.includes(f.path)).reduce((n, f) => n + f.size, 0) ?? 0
  const runCode = draft.source === "huggingface"
    ? draft.found?.files.filter((f) => f.runs_code && draft.chosen.includes(f.path)).map((f) => f.path) ?? []
    : draft.files.map((f) => f.path.trim()).filter(canRunCode)
  const setFile = (i: number, p: Partial<UrlFile>) => patch({ files: draft.files.map((f, j) => (j === i ? { ...f, ...p } : f)) })
  const badName = draft.name !== "" && !/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(draft.name)

  return (
    <>
      <Section title="Source" subtitle="Meshploy downloads the files to the machine your app runs on, checks them, and keeps them between deploys.">
        <SegmentedControl
          value={draft.source}
          onValueChange={(source) => patch({ source })}
          options={[{ value: "huggingface", label: "Hugging Face" }, { value: "url", label: "Web addresses" }]}
        />
        {draft.source === "huggingface" ? (
          <>
            {!editing && <ModelPicker selected={draft.repo} pending={lookup.isPending ? lookup.variables?.repo : undefined} onPick={(p) => { setFilter(""); lookup.mutate(p) }} />}
            {!editing && <p className="text-xs text-muted-foreground">Or take any other repository.</p>}
            <form
              className="grid items-end gap-3 sm:grid-cols-[1fr_10rem_auto]"
              onSubmit={(e) => { e.preventDefault(); if (draft.repo.trim()) lookup.mutate(undefined) }}
            >
              <Field label="Repository" required>
                <input value={draft.repo} onChange={(e) => patch({ repo: e.target.value, found: null })} placeholder="fal/AuraFace-v1" className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
              </Field>
              <Field label="Branch or commit" term="models.revision">
                <input value={draft.revision} onChange={(e) => patch({ revision: e.target.value, found: null })} placeholder="main" className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
              </Field>
              <Button type="submit" variant="outline" className="h-9.5 gap-1.5" disabled={!draft.repo.trim() || lookup.isPending}>
                {lookup.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
                Show files
              </Button>
            </form>
            <div className="flex items-end gap-3">
              <div className="min-w-0 max-w-xs flex-1">
                <Field label="Token" term="models.token">
                  <Select value={draft.credential || "none"} onValueChange={(v) => { lookup.reset(); patch({ credential: !v || v === "none" ? "" : String(v) }) }}>
                    <SelectTrigger className="w-full" aria-label="Token"><SelectValue>{saved.find((t) => t.id === draft.credential)?.name ?? "None, it is public"}</SelectValue></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="none">None, it is public</SelectItem>
                      {saved.map((t) => <SelectItem key={t.id} value={t.id}>{t.name}</SelectItem>)}
                    </SelectContent>
                  </Select>
                </Field>
              </div>
              <ModelTokensDialog orgId={orgId} projectId={projectId} label="Add a token" className="h-9.5" onAdded={(id) => { lookup.reset(); patch({ credential: id }) }} />
            </div>
            {lookup.isError && <p role="alert" className="text-xs text-destructive">{(lookup.error as Error).message}</p>}
            {draft.found?.gated && !draft.credential && (
              <p role="alert" className="text-xs text-amber-400">This repository asks people to accept its terms first. Accept them on Hugging Face, then choose a token of that account.</p>
            )}
            {draft.found && (!draft.found.gated || draft.credential) && (
              <div className="space-y-3">
                <p className="text-xs text-muted-foreground">
                  Commit <code className="font-mono text-foreground/80">{draft.found.revision.slice(0, 12)}</code>. License: <span className="text-foreground/80">{draft.found.license || "not stated"}</span>. Read it before you use the model for your business.
                </p>
                {draft.found.files.length > 8 && (
                  <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter files" aria-label="Filter files" className={inputCls} />
                )}
                <div className="max-h-72 divide-y divide-border/40 overflow-y-auto rounded-lg border border-border/60" role="group" aria-label="Files">
                  {shown.map((f) => (
                    <label key={f.path} className="flex cursor-pointer items-center gap-3 px-3 py-2 hover:bg-muted/20">
                      <input
                        type="checkbox" className="size-4 shrink-0 accent-primary" checked={draft.chosen.includes(f.path)}
                        onChange={(e) => patch({ chosen: e.target.checked ? [...draft.chosen, f.path] : draft.chosen.filter((p) => p !== f.path) })}
                      />
                      <span className="min-w-0 flex-1 truncate font-mono text-xs">{f.path}</span>
                      <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{formatBytes(f.size)}</span>
                    </label>
                  ))}
                  {shown.length === 0 && <p className="px-3 py-4 text-xs text-muted-foreground">No file matches.</p>}
                </div>
                <p className="text-xs text-muted-foreground" data-testid="model-chosen">
                  {draft.chosen.length === 0 ? "Choose the files your app reads. You rarely need all of them." : `${draft.chosen.length} chosen, ${formatBytes(chosenSize)}`}
                </p>
              </div>
            )}
            {editing && !draft.found && <p className="text-xs text-muted-foreground">Show the files again to choose others, or to take a newer commit.</p>}
          </>
        ) : (
          <div className="space-y-3">
            {draft.files.map((f, i) => (
              <div key={i} className="space-y-3 rounded-lg border border-border/60 p-3">
                <Field label="Address" required>
                  <input
                    value={f.url} placeholder="https://example.com/model.onnx" className={cn(inputCls, "font-mono text-xs")} spellCheck={false}
                    onChange={(e) => setFile(i, { url: e.target.value, ...(f.path === "" || f.path === nameFrom(f.url) ? { path: nameFrom(e.target.value) } : {}) })}
                  />
                </Field>
                <div className="grid items-end gap-3 sm:grid-cols-[1fr_1fr_auto]">
                  <Field label="File name" required>
                    <input value={f.path} onChange={(e) => setFile(i, { path: e.target.value })} placeholder="model.onnx" className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
                  </Field>
                  <Field label="SHA-256" term="models.checksum">
                    <input value={f.sha256} onChange={(e) => setFile(i, { sha256: e.target.value })} placeholder="Optional" className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
                  </Field>
                  <Button type="button" size="icon" variant="ghost" className="size-9.5 text-muted-foreground hover:text-destructive" aria-label={`Remove file ${i + 1}`} disabled={draft.files.length === 1} onClick={() => patch({ files: draft.files.filter((_, j) => j !== i) })}>
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            ))}
            <Button type="button" size="sm" variant="outline" className="gap-1.5" onClick={() => patch({ files: [...draft.files, emptyFile] })}>
              <Plus className="h-3.5 w-3.5" /> Add file
            </Button>
          </div>
        )}
      </Section>
      {runCode.length > 0 && <RunsCode files={runCode} />}
      <Section title="Details">
        <Field label="Name" required>
          <input value={draft.name} onChange={(e) => patch({ name: e.target.value })} placeholder="auraface" className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
          <p className={cn("mt-1.5 text-[11px]", badName ? "text-destructive" : "text-muted-foreground/70")}>
            {badName ? "Use small letters, digits and dashes" : <>Your app finds the files in <code className="font-mono">/models/{draft.name || "name"}</code>, unless you choose another folder.</>}
          </p>
        </Field>
        {draft.source === "url" && (
          <Field label="Most space it may take, in GB">
            <input type="number" min={1} max={500} value={draft.storageGb} onChange={(e) => patch({ storageGb: e.target.value })} placeholder="1" className={cn(inputCls, "max-w-32")} />
          </Field>
        )}
      </Section>
    </>
  )
}
