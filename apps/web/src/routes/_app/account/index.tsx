import { SettingsWorkspace } from "@/components/layout/settings-workspace"
import { createFileRoute, Link } from "@tanstack/react-router"
import { useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Copy, Loader2, RefreshCw, ShieldCheck, ShieldOff, X } from "lucide-react"
import QRCode from "qrcode"
import { Button } from "@/components/ui/button"
import { auth as authApi, orgs as orgsApi } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { RemoveMember } from "@/components/users/remove-member"
import { Section, Field, inputCls } from "@/components/services/form-primitives"
import { PasswordInput } from "@/components/forms/password-input"
import { cn } from "@/lib/utils"
import { useMe } from "@/components/auth/use-me"
import { ConsoleSessions } from "@/components/auth/connected-sessions"

export const Route = createFileRoute("/_app/account/")({
  component: AccountPage,
})

function AccountPage() {
  const token = useAuthStore((s) => s.token)!
  const userId = useAuthStore((s) => s.userId)
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const { data: members = [] } = useQuery({
    queryKey: ["org-members", orgId],
    queryFn: () => orgsApi.listMembers(orgId!, token),
    enabled: !!orgId,
  })
  // The owner cannot leave.
  const leaving = members.find((m) => m.user_id === userId && m.role !== "owner")

  return (
    <div className="console-page settings-page space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Account</h1>
        <p className="text-sm text-muted-foreground mt-0.5">Manage your personal profile and security settings</p>
      </div>

      <SettingsWorkspace sections={[["account-profile", "Profile"], ["account-password", "Password"], ["account-security", "Two-factor authentication"], ["account-sessions", "Where you're signed in"], ...(leaving ? [["account-leave", "Leave the workspace"] as [string, string]] : [])]}>
        <div id="account-profile"><ProfileSection /></div>
        <div id="account-password"><PasswordSection /></div>
        <div id="account-security"><TwoFactorSection /></div>
        <div id="account-sessions">
          <Section title="Where you're signed in" subtitle="Each browser signed in to the console as you. A sign-in lasts a day; changing your password or turning two-factor off signs out all but this one.">
            <div className="space-y-4">
              <ConsoleSessions />
              <p className="text-xs text-muted-foreground">AI assistants and CLIs signed in as you are on the <Link to="/connectors" className="text-primary hover:underline">Connectors</Link> page.</p>
            </div>
          </Section>
        </div>
        {leaving && <div id="account-leave"><RemoveMember member={leaving} orgId={orgId!} token={token} /></div>}
      </SettingsWorkspace>
    </div>
  )
}

function ProfileSection() {
  const { data: me, isLoading } = useMe()

  return (
    <Section title="Profile" subtitle="Your identity on this platform">
      {isLoading ? (
        <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" />
      ) : (
        <div className="grid grid-cols-2 gap-4">
          <Field label="Username">
            <input value={me?.username ?? ""} readOnly className={cn(inputCls, "opacity-60 cursor-default")} />
          </Field>
          <Field label="Email">
            <input value={me?.email ?? ""} readOnly className={cn(inputCls, "opacity-60 cursor-default")} />
          </Field>
        </div>
      )}
    </Section>
  )
}

function PasswordSection() {
  const token = useAuthStore((s) => s.token)!
  const [current, setCurrent] = useState("")
  const [next, setNext] = useState("")
  const [confirm, setConfirm] = useState("")
  const [success, setSuccess] = useState(false)
  const qc = useQueryClient()
  const { data: me } = useMe()

  const changeMut = useMutation({
    mutationFn: () => authApi.changePassword(current, next, token),
    onSuccess: () => {
      // Every other sign-in has just ended.
      qc.invalidateQueries({ queryKey: ["console-sessions"] })
      setCurrent("")
      setNext("")
      setConfirm("")
      setSuccess(true)
      setTimeout(() => setSuccess(false), 3000)
    },
  })

  const mismatch = confirm.length > 0 && next !== confirm
  const canSave = current.length > 0 && next.length >= 8 && next === confirm && !changeMut.isPending

  return (
    <Section title="Password" subtitle="Choose a strong password of at least 8 characters">
      <div className="space-y-3">
        <Field label="Current password" required>
          <input
            type="password"
            value={current}
            onChange={(e) => setCurrent(e.target.value)}
            placeholder="••••••••"
            className={inputCls}
            autoComplete="current-password"
          />
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="New password" required>
            <input
              type="password"
              value={next}
              onChange={(e) => setNext(e.target.value)}
              placeholder="••••••••"
              className={inputCls}
              autoComplete="new-password"
            />
          </Field>
          <Field label="Confirm new password" required>
            <input
              type="password"
              value={confirm}
              onChange={(e) => setConfirm(e.target.value)}
              placeholder="••••••••"
              className={cn(inputCls, mismatch && "border-destructive/60 focus:ring-destructive/30")}
              autoComplete="new-password"
            />
          </Field>
        </div>
        {me?.totp_enabled && (
          <p className="text-xs text-muted-foreground">
            Your trusted devices will ask for a two-factor code again. Have your authenticator app or a recovery code at hand.
          </p>
        )}
        {mismatch && <p className="text-xs text-destructive">Passwords don't match</p>}
        {changeMut.isError && (
          <p className="text-xs text-destructive">{(changeMut.error as Error).message}</p>
        )}
        {success && <p className="text-xs text-emerald-400">Password updated successfully</p>}
        <Button size="sm" disabled={!canSave} onClick={() => changeMut.mutate()} className="gap-1.5">
          {changeMut.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          Update password
        </Button>
      </div>
    </Section>
  )
}

function TwoFactorSection() {
  const token = useAuthStore((s) => s.token)!
  const qc = useQueryClient()

  type Step = "idle" | "password" | "verify" | "codes" | "disable" | "regenerate" | "forget"
  const [step, setStep] = useState<Step>("idle")
  const [qrDataUrl, setQrDataUrl] = useState("")
  const [secret, setSecret] = useState("")
  const [code, setCode] = useState("")
  const [password, setPassword] = useState("")
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([])
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const { data: me, isLoading } = useMe()

  const showError = (err: Error) => setError(err.message)

  const setupMut = useMutation({
    mutationFn: () => authApi.setupTOTP(password, token),
    onSuccess: async (data) => {
      const url = await QRCode.toDataURL(data.otp_url, { width: 180, margin: 1 })
      setQrDataUrl(url)
      setSecret(data.secret)
      setStep("verify")
    },
    onError: showError,
  })

  const enableMut = useMutation({
    mutationFn: () => authApi.enableTOTP(code, token),
    onSuccess: (data) => {
      qc.invalidateQueries({ queryKey: ["me"] })
      setRecoveryCodes(data.recovery_codes)
      setStep("codes")
    },
    onError: showError,
  })

  const disableMut = useMutation({
    mutationFn: () => authApi.disableTOTP(code, token),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["me"] })
      qc.invalidateQueries({ queryKey: ["console-sessions"] })
      setStep("idle")
    },
    onError: showError,
  })

  const regenMut = useMutation({
    mutationFn: () => authApi.regenerateRecoveryCodes(code, token),
    onSuccess: (data) => {
      setRecoveryCodes(data.recovery_codes)
      setStep("codes")
    },
    onError: showError,
  })

  const forgetMut = useMutation({
    mutationFn: () => authApi.forgetTrustedDevices(token),
    onSuccess: () => setStep("idle"),
    onError: showError,
  })

  const [lastStep, setLastStep] = useState(step)
  if (step !== lastStep) {
    setLastStep(step)
    setCode(""); setPassword(""); setError(null)
  }

  function copyAll() {
    navigator.clipboard.writeText(recoveryCodes.join("\n"))
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }

  if (isLoading) return null
  const enabled = me?.totp_enabled ?? false

  return (
    <Section
      title="Two-Factor Authentication"
      subtitle="Add an extra layer of security with a TOTP authenticator app"
    >
      {step === "idle" && (
        <div className="space-y-3">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2.5">
              {enabled ? (
                <>
                  <ShieldCheck className="h-4 w-4 text-emerald-400" />
                  <span className="text-sm text-emerald-400">Enabled</span>
                </>
              ) : (
                <>
                  <ShieldOff className="h-4 w-4 text-muted-foreground/50" />
                  <span className="text-sm text-muted-foreground">Not configured</span>
                </>
              )}
            </div>
            {enabled ? (
              <Button size="sm" variant="outline" className="gap-1.5 h-7 text-xs text-destructive border-destructive/30 hover:bg-destructive/10" onClick={() => setStep("disable")}>
                <X className="h-3 w-3" /> Disable
              </Button>
            ) : (
              <Button size="sm" variant="outline" className="gap-1.5 h-7 text-xs" onClick={() => setStep("password")}>
                <ShieldCheck className="h-3 w-3" />
                Enable 2FA
              </Button>
            )}
          </div>
          {enabled && (
            <div className="flex items-center gap-4">
              <button
                onClick={() => setStep("regenerate")}
                className="text-xs text-muted-foreground/60 hover:text-muted-foreground transition-colors"
              >
                Regenerate recovery codes
              </button>
              <button
                onClick={() => setStep("forget")}
                className="text-xs text-muted-foreground/60 hover:text-muted-foreground transition-colors"
              >
                Forget trusted devices
              </button>
            </div>
          )}
        </div>
      )}

      {step === "password" && (
        <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); setupMut.mutate() }}>
          <Field label="Confirm your password" required>
            <PasswordInput
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className={inputCls}
              autoComplete="current-password"
              aria-label="Confirm your password"
              autoFocus
            />
          </Field>
          {error && <p className="text-xs text-destructive">{error}</p>}
          <div className="flex items-center gap-2">
            <Button size="sm" type="submit" disabled={password.length === 0 || setupMut.isPending}>
              {setupMut.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin mr-1.5" />}
              Continue
            </Button>
            <Button size="sm" type="button" variant="ghost" onClick={() => setStep("idle")}>Cancel</Button>
          </div>
        </form>
      )}

      {step === "forget" && (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground">
            Every device you trusted will ask for a two-factor code at its next sign-in. Have your authenticator app or a recovery code at hand.
          </p>
          {error && <p className="text-xs text-destructive">{error}</p>}
          <div className="flex items-center gap-2">
            <Button size="sm" onClick={() => forgetMut.mutate()} disabled={forgetMut.isPending}>
              {forgetMut.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin mr-1.5" />}
              Forget devices
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setStep("idle")}>Cancel</Button>
          </div>
        </div>
      )}

      {step === "verify" && (
        <div className="space-y-4">
          <p className="text-xs text-muted-foreground">
            Scan this QR code with your authenticator app (Google Authenticator, Authy, etc.), then enter the 6-digit code to confirm.
          </p>
          <div className="flex gap-5 items-start">
            {qrDataUrl && (
              <img src={qrDataUrl} alt="TOTP QR code" className="rounded-lg border border-border/60 shrink-0" width={116} height={116} />
            )}
            <div className="space-y-2 flex-1 min-w-0">
              <div className="space-y-0.5">
                <p className="text-[11px] text-muted-foreground/60 uppercase tracking-wider">Manual entry key</p>
                <code className="text-xs font-mono text-foreground/80 break-all">{secret}</code>
              </div>
              <div className="flex flex-col gap-1.5 pt-1">
                <label className="text-xs text-muted-foreground/60">Verification code</label>
                <input
                  value={code}
                  onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                  placeholder="000000"
                  className={cn(inputCls, "font-mono tracking-widest text-center w-32")}
                  maxLength={6}
                  autoFocus
                  onKeyDown={(e) => { if (e.key === "Enter" && code.length === 6) enableMut.mutate() }}
                />
              </div>
            </div>
          </div>
          {error && <p className="text-xs text-destructive">{error}</p>}
          <div className="flex items-center gap-2">
            <Button size="sm" onClick={() => enableMut.mutate()} disabled={code.length !== 6 || enableMut.isPending}>
              {enableMut.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin mr-1.5" />}
              Verify &amp; Enable
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setStep("idle")}>Cancel</Button>
          </div>
        </div>
      )}

      {step === "codes" && (
        <div className="space-y-4">
          <div className="rounded-md border border-amber-500/20 bg-amber-500/5 px-4 py-3">
            <p className="text-xs text-amber-400 font-medium">Save these recovery codes</p>
            <p className="text-xs text-muted-foreground mt-1">
              Store them somewhere safe. Each code can only be used once. These won't be shown again.
            </p>
          </div>
          <div className="grid sm:grid-cols-2 gap-1.5">
            {recoveryCodes.map((c) => (
              <code key={c} className="text-xs font-mono bg-muted/30 border border-border/40 rounded px-2.5 py-1.5 text-foreground/80 tracking-wider">
                {c}
              </code>
            ))}
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="outline" className="gap-1.5" onClick={copyAll}>
              <Copy className="h-3.5 w-3.5" />
              {copied ? "Copied!" : "Copy all"}
            </Button>
            <Button size="sm" onClick={() => setStep("idle")}>Done</Button>
          </div>
        </div>
      )}

      {step === "disable" && (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground">Enter your current authenticator code, or a recovery code if you lost your authenticator, to confirm disabling 2FA.</p>
          <input
            value={code}
            onChange={(e) => setCode(e.target.value.replace(/\s/g, ""))}
            placeholder="000000"
            aria-label="Authenticator or recovery code"
            autoComplete="one-time-code"
            className={cn(inputCls, "font-mono text-center w-64")}
            maxLength={32}
            autoFocus
            onKeyDown={(e) => { if (e.key === "Enter" && code.length >= 6) disableMut.mutate() }}
          />
          {error && <p className="text-xs text-destructive">{error}</p>}
          <div className="flex items-center gap-2">
            <Button size="sm" variant="destructive" onClick={() => disableMut.mutate()} disabled={code.length < 6 || disableMut.isPending}>
              {disableMut.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin mr-1.5" />}
              Confirm Disable
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setStep("idle")}>Cancel</Button>
          </div>
        </div>
      )}

      {step === "regenerate" && (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground">
            Enter your authenticator code to generate a new set of recovery codes. Your existing codes will be invalidated immediately.
          </p>
          <input
            value={code}
            onChange={(e) => setCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
            placeholder="000000"
            className={cn(inputCls, "font-mono tracking-widest text-center w-32")}
            maxLength={6}
            autoFocus
            onKeyDown={(e) => { if (e.key === "Enter" && code.length === 6) regenMut.mutate() }}
          />
          {error && <p className="text-xs text-destructive">{error}</p>}
          <div className="flex items-center gap-2">
            <Button size="sm" className="gap-1.5" onClick={() => regenMut.mutate()} disabled={code.length !== 6 || regenMut.isPending}>
              {regenMut.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
              Regenerate
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setStep("idle")}>Cancel</Button>
          </div>
        </div>
      )}
    </Section>
  )
}
