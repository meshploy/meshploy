import { Select, SelectTrigger, SelectValue, SelectContent, SelectItem } from "@/components/ui/select"

/**
 * A labelled choice from a list. The menu grows to its longest option, never
 * narrower than the button and at most about 28rem; anything longer is cut
 * with an ellipsis and shown whole on hover, as is the button's own text. A
 * short option has no hover text: it is already whole.
 */
export function OptionSelect({ label, value, onChange, options, className }: { label: string; value: string; onChange: (value: string) => void; options: { value: string; label: string }[]; className?: string }) {
  const current = options.find(option => option.value === value)?.label ?? label
  return (
    <Select value={value} onValueChange={v => { if (v !== null) onChange(v) }}>
      <SelectTrigger aria-label={label} title={current.length > 24 ? current : undefined} className={`console-option-select h-10 min-w-0 ${className ?? ""}`}>
        <SelectValue><span className="min-w-0 truncate">{current}</span></SelectValue>
      </SelectTrigger>
      <SelectContent className="w-auto min-w-(--anchor-width) max-w-[min(28rem,var(--available-width))]">
        {options.map(option => (
          <SelectItem key={option.value} value={option.value} title={option.label.length > 32 ? option.label : undefined} className="[&>*:last-child]:min-w-0">
            <span className="min-w-0 truncate">{option.label}</span>
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
