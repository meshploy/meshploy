"use client"

import { cn } from "@/lib/utils"

interface SegmentedOption<T extends string> {
  value: T
  label: string
  icon?: React.ReactNode
}

interface SegmentedControlProps<T extends string> {
  value: T
  onValueChange: (value: T) => void
  options: SegmentedOption<T>[]
  /** track: a larger control on a sunken track, for a choice that leads a form. */
  variant?: "default" | "track"
  className?: string
}

export function SegmentedControl<T extends string>({
  value,
  onValueChange,
  options,
  variant = "default",
  className,
}: SegmentedControlProps<T>) {
  const track = variant === "track"
  return (
    <div
      className={cn(
        // w-fit, because inline-flex is not enough: as a child of a flex column
        // the default align-self stretches the track to the container's width
        // while the buttons keep their own, leaving empty track to the right.
        // An explicit width beats stretch, and in a flex row the cross axis is
        // vertical so nothing here changes.
        "inline-flex w-fit",
        track
          ? "gap-0.5 rounded-lg border border-border bg-background p-[3px] text-[13px]"
          : "items-stretch rounded-md border border-border/60 overflow-hidden text-xs",
        className
      )}
    >
      {options.map((opt, i) => (
        <button
          key={opt.value}
          type="button"
          aria-pressed={value === opt.value}
          onClick={() => onValueChange(opt.value)}
          className={cn(
            "flex items-center gap-1.5 transition-colors whitespace-nowrap",
            track
              ? "rounded-md px-3.5 py-1 outline-none focus-visible:ring-2 focus-visible:ring-ring"
              : "px-3 py-1.5",
            value === opt.value
              ? track ? "bg-accent text-foreground" : "bg-primary/10 text-primary"
              : cn("text-muted-foreground hover:text-foreground", !track && "hover:bg-muted/30"),
            !track && i > 0 && "border-l border-border/60"
          )}
        >
          {opt.icon}
          {opt.label}
        </button>
      ))}
    </div>
  )
}
