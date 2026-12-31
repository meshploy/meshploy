import { cn } from "@/lib/utils"
import type { ApiModelCopy } from "@/lib/api"
import { copyText } from "@/components/models/model-copy"

export function CopyStatus({ copy }: { copy: ApiModelCopy }) {
  const percent = copy.bytes_total > 0 ? Math.min(100, Math.round((copy.bytes_done / copy.bytes_total) * 100)) : 0
  return (
    <span className="inline-flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
      {copy.status === "downloading" ? (
        <span className="h-1.5 w-20 overflow-hidden rounded-full bg-muted" role="progressbar" aria-label={`Downloading to ${copy.node_name}`} aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100}>
          <span className="block h-full rounded-full bg-amber-400 transition-[width]" style={{ width: `${percent}%` }} />
        </span>
      ) : (
        <span className={cn("size-1.5 rounded-full", copy.status === "failed" ? "bg-red-400" : copy.outdated ? "bg-muted-foreground/50" : "bg-emerald-400")} />
      )}
      <span className="tabular-nums">{copyText(copy)}</span>
    </span>
  )
}
