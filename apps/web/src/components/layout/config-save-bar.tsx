import { ReauthCancelled } from "@/store/reauth-store"
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react"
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
import { ConfigSaveContext, type Entry } from "@/components/layout/config-draft"

export function ConfigSaveBar({ children }: { children: ReactNode }) {
  const entries = useRef(new Set<() => Entry>())
  const [dirty, setDirty] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  const [context] = useState(() => {
    const notify = () => setDirty([...entries.current].some((get) => get().dirty))
    return {
      register: (get: () => Entry) => {
        entries.current.add(get)
        return () => {
          entries.current.delete(get)
          notify()
        }
      },
      notify,
    }
  })
  const shouldBlock = useCallback(
    () => busy || [...entries.current].some((get) => get().dirty),
    [busy]
  )
  const blocker = useBlocker({ shouldBlockFn: shouldBlock, withResolver: true })
  useEffect(() => {
    if (!dirty && !busy) return
    const warn = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ""
    }
    window.addEventListener("beforeunload", warn)
    return () => window.removeEventListener("beforeunload", warn)
  }, [dirty, busy])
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
    <ConfigSaveContext value={context}>
      <div className="config-draft-page">
        <fieldset disabled={busy} className="min-w-0 border-0 p-0 m-0">
          {children}
        </fieldset>
        {(dirty || busy) && (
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
    </ConfigSaveContext>
  )
}
