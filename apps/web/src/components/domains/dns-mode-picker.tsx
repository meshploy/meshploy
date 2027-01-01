import { cn } from "@/lib/utils"
import type { DnsMode } from "@/lib/api/domains"
import { DNS_MODES } from "@/components/domains/dns-modes"

export function DnsModePicker({
  value,
  onChange,
  disabled,
}: {
  value: DnsMode
  onChange: (mode: DnsMode) => void
  disabled?: boolean
}) {
  return (
    <div className="space-y-2" role="radiogroup" aria-label="DNS mode">
      {DNS_MODES.map((m) => {
        const selected = value === m.value
        return (
          <button
            key={m.value}
            type="button"
            role="radio"
            aria-checked={selected}
            disabled={disabled}
            onClick={() => onChange(m.value)}
            className={cn(
              "flex w-full items-start gap-3 rounded-lg border px-3 py-2.5 text-left transition-colors",
              selected ? "border-primary bg-primary/5" : "border-border/60 bg-card",
              !selected && !disabled && "hover:border-border hover:bg-muted/20",
              disabled && "opacity-60 cursor-not-allowed"
            )}
          >
            <span
              className={cn(
                "mt-0.5 size-3.5 shrink-0 rounded-full border-2",
                selected ? "border-primary bg-primary/30" : "border-border"
              )}
            />
            <span className="min-w-0 space-y-0.5">
              <span className="block text-xs font-medium text-foreground">{m.label}</span>
              <span className="block text-xs text-muted-foreground">{m.detail}</span>
            </span>
          </button>
        )
      })}
    </div>
  )
}
