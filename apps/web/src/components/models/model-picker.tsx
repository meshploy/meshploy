import { useState } from "react"
import { Loader2 } from "lucide-react"
import { cn, formatBytes } from "@/lib/utils"
import { modelCategories, type ModelPick } from "./model-picks"

/** Models to start from, by what they are for. */
export function ModelPicker({ selected, pending, onPick }: {
  /** The repository in the form. */
  selected: string
  /** The repository being looked up, if it came from here. */
  pending?: string
  onPick: (pick: ModelPick) => void
}) {
  const [category, setCategory] = useState(modelCategories[0].id)
  const { label, picks } = modelCategories.find((c) => c.id === category)!
  return (
    <div className="space-y-3" data-testid="model-picker">
      <div className="flex flex-wrap gap-2" role="group" aria-label="What the model is for">
        {modelCategories.map((c) => (
          <button
            key={c.id} type="button" aria-pressed={c.id === category} onClick={() => setCategory(c.id)}
            className={cn("rounded-full border px-3 py-1 text-xs transition-colors", c.id === category ? "border-primary/50 bg-primary/10 text-primary" : "border-border/60 text-muted-foreground hover:text-foreground")}
          >
            {c.label}
          </button>
        ))}
      </div>
      <div className="grid gap-3 sm:grid-cols-2" role="group" aria-label={label}>
        {picks.map((p) => (
          <button
            key={p.repo} type="button" aria-pressed={p.repo === selected} disabled={!!pending} onClick={() => onPick(p)}
            className={cn("rounded-lg border p-4 text-left transition-colors disabled:cursor-wait", p.repo === selected ? "border-primary/50 bg-primary/5" : "border-border/60 hover:border-primary/40 hover:bg-muted/20")}
          >
            <span className="flex items-center justify-between gap-3">
              <span className="text-sm font-medium text-foreground">{p.title}</span>
              {pending === p.repo ? <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" /> : <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{formatBytes(p.files.reduce((n, f) => n + f[1], 0))}</span>}
            </span>
            <span className="mt-1.5 block text-xs text-muted-foreground">{p.about}</span>
            <span className="mt-2 block text-[11px] text-muted-foreground/70">{p.files.some((f) => f[0].endsWith(".gguf")) ? "Runs as an API your apps call" : `Your app reads it with ${p.runsWith}`}</span>
          </button>
        ))}
      </div>
    </div>
  )
}
