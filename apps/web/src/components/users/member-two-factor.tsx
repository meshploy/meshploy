import { useState } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { Link } from "@tanstack/react-router"
import { Loader2 } from "lucide-react"
import { useMe } from "@/components/auth/use-me"
import { PasswordInput } from "@/components/forms/password-input"
import { Field, inputCls } from "@/components/services/form-primitives"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { orgs as orgsApi, type ApiOrgMember } from "@/lib/api"
import { cn } from "@/lib/utils"
import { useOrgRole } from "@/store/org-store"

/**
 * Whether a member signs in with two-factor, and turning it off for one who
 * lost their phone and recovery codes: the owner for anyone else, an admin for
 * a plain member. It takes the password and the authenticator code of the
 * person asking, who must use two-factor too.
 */
export function MemberTwoFactor({ member, orgId, token }: { member: ApiOrgMember; orgId: string; token: string }) {
  const qc = useQueryClient()
  const role = useOrgRole()
  const { data: me } = useMe()
  const [open, setOpen] = useState(false)
  const [password, setPassword] = useState("")
  const [code, setCode] = useState("")
  const { mutate: reset, isPending, error, reset: clearError } = useMutation({
    mutationFn: () => orgsApi.resetMemberTOTP(orgId, member.user_id, password, code, token),
    onSuccess: () => {
      close()
      for (const key of ["org-members", "org-console-sessions", "session-counts"]) qc.invalidateQueries({ queryKey: [key, orgId] })
    },
  })
  function close() {
    setOpen(false)
    setPassword("")
    setCode("")
    clearError()
  }

  if (member.totp_enabled === undefined) return <span className="text-muted-foreground">Not shown: also in another workspace</span>
  if (!member.totp_enabled) return <>Off</>
  const allowed = !!me && me.id !== member.user_id && (role === "owner" || (role === "admin" && member.role === "member"))
  return (
    <span className="inline-flex flex-wrap items-center justify-end gap-2">
      On
      {allowed && <Button size="sm" variant="outline" className="h-7 text-xs" disabled={!me.totp_enabled} onClick={() => setOpen(true)}>Reset</Button>}
      {allowed && !me.totp_enabled && (
        <span className="w-full text-xs text-muted-foreground">
          To reset it, first turn on two-factor on <Link to="/account" className="text-primary hover:underline">your Account page</Link>.
        </span>
      )}
      <Dialog open={open} onOpenChange={(o) => { if (!o) close() }}>
        <DialogContent className="sm:max-w-md">
          <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); reset() }}>
            <DialogHeader>
              <DialogTitle>Reset two-factor for {member.user_name}?</DialogTitle>
              <DialogDescription>
                For someone who lost their phone and recovery codes: check it is really them asking. Their password alone will sign them in until they turn two-factor on again, and they are signed out of the console everywhere.
              </DialogDescription>
            </DialogHeader>
            <Field label="Your own password" required>
              <PasswordInput
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className={inputCls}
                autoComplete="current-password"
                aria-label="Your own password"
                autoFocus
              />
            </Field>
            <Field label="Your own two-factor code" required>
              <input
                value={code}
                onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                placeholder="000000"
                className={cn(inputCls, "font-mono tracking-widest")}
                inputMode="numeric"
                autoComplete="one-time-code"
                aria-label="Your own two-factor code"
              />
            </Field>
            {error && <p role="alert" className="text-xs text-destructive">{error.message}</p>}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={close}>Cancel</Button>
              <Button type="submit" variant="destructive" disabled={password.length === 0 || code.length !== 6 || isPending}>
                {isPending && <Loader2 className="size-3.5 animate-spin" />}
                Reset two-factor
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </span>
  )
}
