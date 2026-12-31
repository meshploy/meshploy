/** Millicores of a Kubernetes CPU quantity: "250m", "1", "1.5". */
export function cpuMillis(v: string): number | null {
  const s = v.trim()
  const m = /^(\d+(?:\.\d+)?)(m?)$/.exec(s)
  if (!m) return null
  const n = parseFloat(m[1])
  return m[2] ? n : n * 1000
}

export function formatCpu(v: string): string {
  const m = cpuMillis(v)
  if (m === null) return v
  return `${+(m / 1000).toFixed(3)} CPU`
}

const MEMORY_UNITS: Record<string, number> = {
  "": 1, k: 1e3, K: 1e3, M: 1e6, G: 1e9, T: 1e12, Ki: 1024, Mi: 1024 ** 2, Gi: 1024 ** 3, Ti: 1024 ** 4,
}

/** Bytes of a Kubernetes memory quantity: "512Mi", "2Gi", "1G". */
export function memoryBytes(v: string): number | null {
  const m = /^(\d+(?:\.\d+)?)(Ki|Mi|Gi|Ti|k|K|M|G|T)?$/.exec(v.trim())
  if (!m) return null
  return parseFloat(m[1]) * MEMORY_UNITS[m[2] ?? ""]
}

export function formatMemory(v: string): string {
  const b = memoryBytes(v)
  if (b === null) return v
  const gib = b / 1024 ** 3
  return gib >= 1 ? `${+gib.toFixed(2)} GiB` : `${+(b / 1024 ** 2).toFixed(0)} MiB`
}
