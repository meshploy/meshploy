import { useState } from "react"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"

const PRESETS = [
  { value: "30", label: "30 days" },
  { value: "90", label: "90 days" },
  { value: "365", label: "1 year" },
  { value: "never", label: "Never" },
  { value: "custom", label: "Custom date…" },
]

const day = 864e5

/** How long a new key lasts unless told otherwise. */
const DEFAULT_DAYS = 90

/** The end a new key gets unless told otherwise. */
export const defaultExpiry = () => new Date(Date.now() + DEFAULT_DAYS * day).toISOString()
const fmt = (d: Date) => d.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" })

/**
 * When a key ends: a few durations, or a date of one's own. Reports the end as
 * an ISO time, undefined for a key that never ends, or null while a date of
 * one's own is still to be picked: no key is made then.
 */
export function ExpiresSelect({ onChange }: { onChange: (expiresAt: string | undefined | null) => void }) {
  const [choice, setChoice] = useState(String(DEFAULT_DAYS))
  const [date, setDate] = useState("")
  const [end, setEnd] = useState<Date | undefined>(() => new Date(Date.now() + DEFAULT_DAYS * day))
  const [tomorrow] = useState(() => new Date(Date.now() + day).toISOString().slice(0, 10))

  const pick = (next: string, nextDate = date) => {
    const at = next === "custom" ? (nextDate ? new Date(nextDate) : undefined) : next === "never" ? undefined : new Date(Date.now() + Number(next) * day)
    setChoice(next); setDate(nextDate); setEnd(at)
    onChange(next === "custom" && !at ? null : at?.toISOString())
  }

  return (
    <div className="flex flex-col gap-2">
      <Select value={choice} onValueChange={(v) => v && pick(v)}>
        <SelectTrigger aria-label="Expires" className="w-full h-9 text-sm bg-muted/20 border-border/60">
          <SelectValue>{PRESETS.find((p) => p.value === choice)?.label.replace("…", "")}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          {PRESETS.map((p) => <SelectItem key={p.value} value={p.value}>{p.label}</SelectItem>)}
        </SelectContent>
      </Select>
      {choice === "custom" && (
        <Input type="date" aria-label="Expiry date" autoFocus value={date}
          min={tomorrow}
          onChange={(e) => pick("custom", e.target.value)} className="h-9 text-sm" />
      )}
      <p className="text-xs text-muted-foreground">{end ? `Ends ${fmt(end)}` : choice === "never" ? "The key never ends by itself" : "Pick the day it ends"}</p>
    </div>
  )
}
