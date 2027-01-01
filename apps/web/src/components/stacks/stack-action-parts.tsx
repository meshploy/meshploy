import { X } from "lucide-react"
import { Switch } from "@/components/ui/switch"
import { type DestroyStackResult } from "@/lib/api"

// Sync and Apply open their rollout, which goes on after the request; what
// is kept here is Destroy's result, which has none.
export type Outcome = { kind: "destroy"; result: DestroyStackResult }

export function OutcomePanel({ outcome, onClose }: { outcome: Outcome; onClose: () => void }) {
  const rows: [string, string[]][] = [["Destroyed", outcome.result.destroyed ?? []],
    ["Volumes deleted", outcome.result.volumes ?? []], ["Routes deleted", outcome.result.routes ?? []]]
  const errors = outcome.result.errors ?? []
  const shown = rows.filter(([, v]) => v.length > 0)
  return (
    <div className="rounded-lg border border-border bg-card px-4 py-3 text-xs space-y-1.5">
      <div className="flex items-center justify-between gap-3">
        <p className="text-sm font-medium">
          Destroyed{shown.length === 0 && errors.length === 0 && (
            <span className="font-normal text-muted-foreground">: nothing was left to remove</span>
          )}
        </p>
        <button type="button" onClick={onClose} aria-label="Dismiss" className="text-muted-foreground hover:text-foreground">
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
      {shown.map(([label, v]) => (
        <p key={label}><span className="text-muted-foreground">{label}: </span>{v.join(", ")}</p>
      ))}
      {errors.map((e) => <p key={e} className="text-destructive">{e}</p>)}
    </div>
  )
}

export function Toggle({ title, text, checked, onChange }: {
  title: string; text: string; checked: boolean; onChange: (v: boolean) => void
}) {
  return (
    <div className="flex items-start justify-between gap-4 rounded-lg border border-border/60 bg-muted/20 p-3">
      <div className="space-y-0.5">
        <p className="text-xs font-medium text-foreground">{title}</p>
        <p className="text-[11px] text-muted-foreground/70">{text}</p>
      </div>
      <Switch checked={checked} onCheckedChange={(v) => onChange(Boolean(v))} />
    </div>
  )
}
