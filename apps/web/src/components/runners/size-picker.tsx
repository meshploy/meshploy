import { RUNNER_SIZES, type RunnerSizeName } from "@/lib/api"
import { cn } from "@/lib/utils"

/** What each of a pool's runners reserves on its machine. */
export function SizePicker({ value, onChange }: { value: RunnerSizeName; onChange: (v: RunnerSizeName) => void }) {
  return (
    <div className="space-y-2">
      <div className="grid grid-cols-3 gap-2" role="radiogroup" aria-label="Runner size">
        {RUNNER_SIZES.map(s => (
          <button key={s.value} type="button" role="radio" aria-checked={value === s.value} onClick={() => onChange(s.value)}
            className={cn("rounded-lg border px-3 py-2 text-left transition-colors",
              value === s.value ? "border-primary/60 bg-primary/10" : "border-border hover:bg-muted/40")}>
            <div className="text-sm font-medium">{s.label}</div>
            <div className="text-xs text-muted-foreground">{s.detail}</div>
          </button>
        ))}
      </div>
      <p className="text-xs text-muted-foreground">Reserved on its machine for each runner, so jobs never fight for CPU. A runner may use twice the CPU while the machine is idle.</p>
    </div>
  )
}
