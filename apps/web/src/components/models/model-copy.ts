import { formatBytes } from "@/lib/utils"
import { type ApiModel, type ApiModelCopy } from "@/lib/api"

/** What a model's copy is doing, in a few words. */
export function copyText(c: ApiModelCopy) {
  if (c.status === "failed") return "Failed"
  if (c.status === "ready") return c.outdated ? "Older files" : "Ready"
  return c.bytes_total > 0 ? `${formatBytes(c.bytes_done)} of ${formatBytes(c.bytes_total)}` : "Starting download"
}

/** Where a model comes from, short enough for a list. */
export function modelOrigin(m: Pick<ApiModel, "source" | "repo" | "revision" | "files">) {
  return m.source === "huggingface" ? `${m.repo} @ ${m.revision.slice(0, 8)}` : `${m.files.length} ${m.files.length === 1 ? "file" : "files"} from an address`
}

/** Whether anything about these models changes by itself soon. */
export const downloading = (list: ApiModel[]) => list.some((m) => m.copies.some((c) => c.status === "downloading"))
