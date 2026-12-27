import { ReauthCancelled } from "@/store/reauth-store"
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
  type Dispatch,
  type SetStateAction,
} from "react"
import { useBlocker } from "@tanstack/react-router"
import { Info, Loader2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog"

type Entry = {
  name: string
  dirty: boolean
  save: () => Promise<unknown>
  reset: () => void
}
const Context = createContext<{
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
  current.current = { value, baseline }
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
  const context = useContext(Context)!
  const latest = useRef<Entry>(null!)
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
  useEffect(() => context.register(() => latest.current), [context])
  useEffect(() => context.notify(), [context, draft.dirty, enabled])
}

export function ConfigSaveBar({ children }: { children: ReactNode }) {
  const entries = useRef(new Set<() => Entry>())
  const [, update] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [context] = useState(() => ({
    register: (get: () => Entry) => {
      entries.current.add(get)
      return () => {
        entries.current.delete(get)
      }
    },
    notify: () => update((n) => n + 1),
  }))
  const dirty = [...entries.current].map((get) => get()).filter((e) => e.dirty)
  const shouldBlock = useCallback(
    () => busy || [...entries.current].some((get) => get().dirty),
    [busy]
  )
  const blocker = useBlocker({ shouldBlockFn: shouldBlock, withResolver: true })
  useEffect(() => {
    if (!dirty.length && !busy) return
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ""
    }
    window.addEventListener("beforeunload", warn)
    return () => window.removeEventListener("beforeunload", warn)
  }, [dirty.length, busy])
  async function save() {
    setBusy(true)
    setError("")
    const pending = [...entries.current]
      .map((get) => get())
      .filter((e) => e.dirty)
    const failures: string[] = []
    // Independent API operations can partially succeed; retain only failed drafts.
    for (const entry of pending) {
      try {
        await entry.save()
      } catch (e) {
        if (e instanceof ReauthCancelled) continue
        failures.push(
          `${entry.name}: ${e instanceof Error ? e.message : "Could not save"}`
        )
      }
    }
    setError(failures.join(" · "))
    setBusy(false)
    context.notify()
  }
  return (
    <Context value={context}>
      <div className="config-draft-page">
        <fieldset disabled={busy} className="min-w-0 border-0 p-0 m-0">
          {children}
        </fieldset>
        {(dirty.length > 0 || busy) && (
          <div className="config-save-position">
            <div
              className="config-save-bar"
              role="region"
              aria-label="Unsaved configuration changes"
            >
              <Info className="size-4 shrink-0 text-primary" />
              <span className="text-sm flex-1" role="status">
                {busy ? "Saving changes…" : "Unsaved changes"}
              </span>
              <Button
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => {
                  // As they are now: a refetch may have moved what they reset to.
                  entries.current.forEach((get) => { if (get().dirty) get().reset() })
                  setError("")
                }}
              >
                Reset
              </Button>
              <Button size="sm" disabled={busy} onClick={save}>
                {busy && <Loader2 className="size-3 animate-spin" />}Save
              </Button>
              {error && (
                <p role="alert" className="config-save-error">
                  Some changes could not be saved. {error}
                </p>
              )}
            </div>
          </div>
        )}
      </div>
      <Dialog
        open={blocker.status === "blocked"}
        onOpenChange={(open) => {
          if (!open && blocker.status === "blocked") blocker.reset()
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Leave with unsaved changes?</DialogTitle>
            <DialogDescription>
              Your configuration edits have not been saved.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => blocker.status === "blocked" && blocker.reset()}
            >
              Keep editing
            </Button>
            <Button
              variant="destructive"
              disabled={busy}
              onClick={() => blocker.status === "blocked" && blocker.proceed()}
            >
              Discard and leave
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Context>
  )
}
