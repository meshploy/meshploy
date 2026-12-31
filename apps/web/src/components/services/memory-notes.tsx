import { MemoryStick } from "lucide-react"
import { type Notes } from "@/components/services/use-memory-notes"

export function MemoryNotes({ notes }: { notes: Notes }) {
  if (notes.length === 0) return null
  return (
    <section aria-label="Memory for the next deploy" className="mb-3 space-y-1.5 rounded-md border border-amber-500/30 bg-amber-500/5 px-3 py-2.5" data-testid="memory-notes">
      {notes.map((n) => (
        <div key={n.kind} className="flex items-start gap-3">
          <MemoryStick className="mt-0.5 size-4 shrink-0 text-amber-400" />
          <div>
            <p className="text-sm font-medium text-amber-300">{n.kind === "no_room" ? "Not enough memory for the next deploy" : "Memory may run short"}</p>
            <p className="text-xs text-muted-foreground">{n.message}</p>
          </div>
        </div>
      ))}
    </section>
  )
}
