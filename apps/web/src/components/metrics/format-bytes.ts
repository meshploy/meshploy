/** Bytes in the largest unit that keeps the number readable. */
export function formatBytes(v: number): string {
  const units = ["B", "KB", "MB", "GB", "TB"]
  let i = 0
  while (Math.abs(v) >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${units[i]}`
}
