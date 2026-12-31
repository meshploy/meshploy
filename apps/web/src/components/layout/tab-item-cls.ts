import { cn } from "@/lib/utils"

/** Class string for a button/manual-active tab. */
export function tabItemCls(isActive: boolean) {
  return cn(
    "px-3.5 py-2 text-xs border-b-2 transition-colors whitespace-nowrap",
    isActive
      ? "text-primary border-b-primary"
      : "text-muted-foreground hover:text-foreground border-b-transparent hover:border-b-border/60"
  )
}
