export const CRON_PRESETS = [
  { label: "Every 5 min", value: "*/5 * * * *" },
  { label: "Hourly",      value: "0 * * * *"   },
  { label: "Daily",       value: "0 0 * * *"   },
  { label: "Weekly",      value: "0 0 * * 0"   },
  { label: "Monthly",     value: "0 0 1 * *"   },
]

export const CONCURRENCY_OPTIONS = [
  { value: "allow",   label: "Allow",   hint: "Multiple runs can overlap." },
  { value: "forbid",  label: "Forbid",  hint: "Skip if already running." },
  { value: "replace", label: "Replace", hint: "Cancel running, start new." },
]
