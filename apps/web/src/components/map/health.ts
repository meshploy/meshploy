import type { Health } from "@/lib/map/graph"

export const HEALTH: Record<Health, { ring: string; dot: string; text: string; label: string }> = {
  ok:      { ring: "border-border/70",                   dot: "bg-emerald-400",         text: "text-emerald-400",      label: "Healthy" },
  warn:    { ring: "border-amber-500/50",                dot: "bg-amber-400",           text: "text-amber-400",        label: "Needs a look" },
  waiting: { ring: "border-amber-500/40 border-dashed",  dot: "bg-amber-400/70",        text: "text-amber-300",        label: "Waiting" },
  bad:     { ring: "border-destructive/70",              dot: "bg-destructive",         text: "text-destructive",      label: "Down" },
  idle:    { ring: "border-border/50",                   dot: "bg-muted-foreground/40", text: "text-muted-foreground", label: "Stopped" },
}
