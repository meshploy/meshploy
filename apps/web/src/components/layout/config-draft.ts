import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type Dispatch, type SetStateAction } from "react"

export type Entry = {
  name: string
  dirty: boolean
  save: () => Promise<unknown>
  reset: () => void
}

export const ConfigSaveContext = createContext<{
  register: (get: () => Entry) => () => void
  notify: () => void
} | null>(null)

const equal = (a: unknown, b: unknown) =>
  JSON.stringify(a) === JSON.stringify(b)

/** A draft of a sorted key list carried onto what the server now holds: what it added and removed, on top. */
export function rebaseKeys(value: string[], baseline: string[], incoming: string[]): string[] {
  const added = value.filter((k) => !baseline.includes(k))
  const removed = new Set(baseline.filter((k) => !value.includes(k)))
  return [...new Set([...incoming.filter((k) => !removed.has(k)), ...added])].sort()
}

/** Keep background query refreshes from replacing an unsaved draft. */
export function useConfigDraft<T>(initial: T) {
  const [value, setValue] = useState(initial)
  const [baseline, setBaseline] = useState(initial)
  const current = useRef({ value, baseline })
  useLayoutEffect(() => { current.current = { value, baseline } })
  // merge, given, carries a pending draft onto what the server now holds, so
  // Save does not undo a change made meanwhile; without it a draft is kept as is.
  const sync = useCallback((incoming: T, merge?: (value: T, baseline: T, incoming: T) => T) => {
    const { value, baseline } = current.current
    const dirty = !equal(value, baseline)
    if (dirty && !merge) return
    const next = dirty ? merge!(value, baseline, incoming) : incoming
    current.current = { value: next, baseline: incoming }
    setValue(next)
    setBaseline(incoming)
  }, [])
  return {
    value,
    setValue: setValue as Dispatch<SetStateAction<T>>,
    sync,
    dirty: !equal(value, baseline),
    reset: () => setValue(baseline),
    // Unless a refetch during the save already brought what the server holds.
    commit: (saved: T) => setBaseline((now) => now === baseline ? saved : now),
  }
}

export function useConfigSave<T>(
  name: string,
  draft: ReturnType<typeof useConfigDraft<T>>,
  save: () => Promise<unknown>,
  enabled = true
) {
  const context = useContext(ConfigSaveContext)!
  const latest = useRef<Entry>(null!)
  useLayoutEffect(() => {
    latest.current = {
      name,
      dirty: enabled && draft.dirty,
      reset: draft.reset,
      save: async () => {
        const snapshot = draft.value
        await save()
        draft.commit(snapshot)
      },
    }
  })
  useEffect(() => context.register(() => latest.current), [context])
  useEffect(() => context.notify(), [context, draft.dirty, enabled])
}
