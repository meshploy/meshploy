import { useState } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { Loader2 } from "lucide-react"
import { useMe } from "@/components/auth/use-me"
import { CodeInput } from "@/components/forms/code-input"
import { PasswordInput } from "@/components/forms/password-input"
import { Field, inputCls } from "@/components/services/form-primitives"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { auth } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useReauthStore } from "@/store/reauth-store"

/** How long confirming lasts: the server's ReauthWindow. */
const CONFIRMED_FOR = "15 minutes"

/**
 * "Confirm it's you": opened by any request the API answers with
 * REAUTH_REQUIRED, which is tried again once the person confirmed: with a
 * code from the authenticator app when they use two-factor, else the password.
 */
export function ReauthDialog() {
  const pending = useReauthStore((s) => s.pending)
  const token = useAuthStore((s) => s.token)
  const qc = useQueryClient()
  const { data: me } = useMe()
  const [password, setPassword] = useState("")
  const [code, setCode] = useState("")
  const { mutate: confirm, isPending, error, reset } = useMutation({
    mutationFn: () => auth.reauth(me?.totp_enabled ? { code } : { password }, token!),
    onSuccess: () => settle(true),
    // Two-factor may have been switched on or off in another tab.
    onError: () => qc.invalidateQueries({ queryKey: ["me"] }),
  })
  function settle(confirmed: boolean) {
    pending?.(confirmed)
    useReauthStore.setState({ pending: null })
    setPassword("")
    setCode("")
    reset()
  }

  return (
    <Dialog open={!!pending} onOpenChange={(o) => { if (!o) settle(false) }}>
      <DialogContent className="sm:max-w-md">
        <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); confirm() }}>
          <DialogHeader>
            <DialogTitle>Confirm it's you</DialogTitle>
            <DialogDescription>
              This action has a lasting impact. You won't be asked again for the next {CONFIRMED_FOR}.
            </DialogDescription>
          </DialogHeader>
          {me?.totp_enabled ? (
            <Field label="Code from your authenticator app">
              <CodeInput value={code} onChange={setCode} aria-label="Code from your authenticator app" autoFocus />
            </Field>
          ) : (
            <Field label="Password">
              <PasswordInput
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className={inputCls}
                autoComplete="current-password"
                aria-label="Password"
                autoFocus
              />
              <p className="text-xs text-muted-foreground">No password, as you sign in by a link? Open the console from it again, then retry.</p>
            </Field>
          )}
          {error && <p role="alert" className="text-xs text-destructive">{error.message}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => settle(false)}>Cancel</Button>
            <Button type="submit" disabled={(me?.totp_enabled ? code.length !== 6 : !password) || isPending}>
              {isPending && <Loader2 className="size-3.5 animate-spin" />}
              Confirm
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
