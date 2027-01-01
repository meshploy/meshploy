import { cn } from "@/lib/utils"
import type { MeshRole } from "@/types"
import { NODE_ROLES } from "@/components/nodes/node-roles"

export function RolePicker({
  value,
  onChange,
  options = NODE_ROLES,
  busy,
  label = "What this node is for",
}: {
  value: MeshRole
  onChange: (role: MeshRole) => void
  options?: typeof NODE_ROLES
  /** The role a change is in flight for, so the row it is on can say so. */
  busy?: MeshRole | null
  label?: string
}) {
  return (
    <div className="space-y-2" role="radiogroup" aria-label={label}>
      {options.map((r) => {
        const selected = value === r.value
        const pending = busy === r.value
        return (
          <button
            key={r.value}
            type="button"
            role="radio"
            aria-checked={selected}
            disabled={!!busy}
            onClick={() => onChange(r.value)}
            className={cn(
              "flex w-full items-start gap-3 rounded-lg border px-3 py-2.5 text-left transition-colors",
              selected ? "border-primary bg-primary/5" : "border-border/60 bg-card",
              !selected && !busy && "hover:border-border hover:bg-muted/20",
              busy && "opacity-60 cursor-wait"
            )}
          >
            <span
              className={cn(
                "mt-0.5 size-3.5 shrink-0 rounded-full border-2",
                selected ? "border-primary bg-primary/30" : "border-border",
                pending && "animate-pulse"
              )}
            />
            <span className="min-w-0 space-y-0.5">
              <span className="block text-xs font-medium text-foreground">{r.label}</span>
              <span className="block text-xs text-muted-foreground">{r.detail}</span>
            </span>
          </button>
        )
      })}
    </div>
  )
}
