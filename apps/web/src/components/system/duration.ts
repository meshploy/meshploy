export function formatShort(n: number) {
  return n >= 10 ? String(Math.round(n)) : n.toFixed(1).replace(/\.0$/, "")
}

/** "45m", "3h", "2.5d": a duration at the scale it matters. */
export function duration(seconds?: number) {
  if (seconds === undefined) return undefined
  if (seconds < 3600) return `${Math.max(1, Math.round(seconds / 60))}m`
  if (seconds < 86_400) return `${formatShort(seconds / 3600)}h`
  return `${formatShort(seconds / 86_400)}d`
}
