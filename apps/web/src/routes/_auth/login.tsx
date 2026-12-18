import { createFileRoute, Link, redirect, useNavigate } from "@tanstack/react-router"
import { useState } from "react"
import { Loader2, ShieldCheck } from "lucide-react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { auth, orgs, ApiError } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { Button } from "@/components/ui/button"
import { PasswordInput } from "@/components/forms/password-input"
import { safeNext } from "@/lib/safe-next"

export const Route = createFileRoute("/_auth/login")({
  validateSearch: (search: Record<string, unknown>): { next?: string } => ({ next: safeNext(search.next) }),
  loader: async () => {
    const status = await auth.status()
    if (status.registration_open) throw redirect({ to: "/register" })
  },
  component: LoginPage,
})

function LoginPage() {
  const navigate = useNavigate()
  const { next } = Route.useSearch()
  const setAuth = useAuthStore((s) => s.setAuth)
  const setOrgs = useOrgStore((s) => s.setOrgs)
  const queryClient = useQueryClient()

  const isDemo = import.meta.env.VITE_DEMO_MODE === "true"
  const [email, setEmail] = useState(isDemo ? "demo@meshploy.com" : "")
  const [password, setPassword] = useState(isDemo ? "demo" : "")
  const [error, setError] = useState<string | null>(null)

  // TOTP step state
  const [mfaToken, setMfaToken] = useState<string | null>(null)
  const [totpCode, setTotpCode] = useState("")
  const [trustDevice, setTrustDevice] = useState(false)
  const [useRecovery, setUseRecovery] = useState(false)
  const [recoveryCode, setRecoveryCode] = useState("")

  async function finalize(token: string) {
    const payload = JSON.parse(atob(token.split(".")[1]))
    const userId: string = payload.uid
    // Nothing read as the account signed in before is shown to this one.
    queryClient.clear()
    setAuth(token, userId)
    const orgList = await orgs.list(token)
    setOrgs(orgList.map((o) => ({ id: o.id, name: o.name, slug: o.slug })))
    if (next) navigate({ href: next })
    else navigate({ to: "/" })
  }

  const showError = (err: Error) => setError(err instanceof ApiError ? err.detail : "Something went wrong")

  const loginMutation = useMutation({
    mutationFn: () => auth.login(email, password),
    onSuccess: async (result) => {
      if (result.totp_required && result.mfa_token) {
        setMfaToken(result.mfa_token)
        setError(null)
        return
      }
      await finalize(result.token!)
    },
    onError: showError,
  })

  const totpMutation = useMutation({
    mutationFn: () => auth.completeTOTPLogin(mfaToken!, totpCode, trustDevice),
    onSuccess: async (result) => { await finalize(result.token) },
    onError: showError,
  })

  const recoveryMutation = useMutation({
    mutationFn: () => auth.completeRecoveryLogin(mfaToken!, recoveryCode),
    onSuccess: async (result) => { await finalize(result.token) },
    onError: showError,
  })

  if (mfaToken) {
    return (
      <div className="space-y-5 sm:rounded-xl sm:border sm:border-border/60 sm:bg-card sm:p-6">
        <div className="flex items-center gap-2.5">
          <ShieldCheck className="h-5 w-5 text-primary" />
          <div>
            <h2 className="text-xl sm:text-base font-semibold text-foreground">Two-Factor Authentication</h2>
            <p className="text-sm text-muted-foreground mt-0.5">
              {useRecovery ? "Enter one of your saved recovery codes" : "Enter the code from your authenticator app"}
            </p>
          </div>
        </div>

        <div className="space-y-3">
          {useRecovery ? (
            <input
              type="text"
              autoComplete="off"
              placeholder="xxxxx-xxxxx-…"
              value={recoveryCode}
              onChange={(e) => setRecoveryCode(e.target.value.toLowerCase())}
              onKeyDown={(e) => { if (e.key === "Enter" && recoveryCode.length > 0) recoveryMutation.mutate() }}
              autoFocus
              className="w-full h-12 sm:h-10 rounded-md border border-border/60 bg-muted/20 px-3 text-center text-base sm:text-sm font-mono tracking-widest text-foreground placeholder:text-muted-foreground/40 focus:outline-none focus:ring-2 focus:ring-ring/50 transition-shadow"
            />
          ) : (
            <>
              <input
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                placeholder="000000"
                maxLength={6}
                value={totpCode}
                onChange={(e) => setTotpCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                onKeyDown={(e) => { if (e.key === "Enter" && totpCode.length === 6) totpMutation.mutate() }}
                autoFocus
                className="w-full h-12 sm:h-10 rounded-md border border-border/60 bg-muted/20 px-3 text-center text-lg font-mono tracking-[0.4em] text-foreground placeholder:text-muted-foreground/40 focus:outline-none focus:ring-2 focus:ring-ring/50 transition-shadow"
              />
              <label className="flex min-h-11 sm:min-h-0 items-center gap-2.5 cursor-pointer select-none">
                <input
                  type="checkbox"
                  checked={trustDevice}
                  onChange={(e) => setTrustDevice(e.target.checked)}
                  className="h-5 w-5 sm:h-3.5 sm:w-3.5 rounded accent-primary cursor-pointer"
                />
                <span className="text-sm sm:text-xs text-muted-foreground">Trust this device for 30 days</span>
              </label>
            </>
          )}

          {error && (
            <p role="alert" className="text-sm sm:text-xs text-destructive bg-destructive/10 border border-destructive/20 rounded-md px-3 py-2">
              {error}
            </p>
          )}

          <Button
            onClick={() => useRecovery ? recoveryMutation.mutate() : totpMutation.mutate()}
            disabled={useRecovery ? recoveryCode.length === 0 || recoveryMutation.isPending : totpCode.length !== 6 || totpMutation.isPending}
            className="w-full h-12 sm:h-9 rounded-md bg-primary text-primary-foreground text-base sm:text-sm font-medium hover:bg-primary/90 disabled:opacity-60 disabled:cursor-not-allowed transition-colors flex items-center justify-center gap-2"
          >
            {(totpMutation.isPending || recoveryMutation.isPending) && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            Verify
          </Button>

          <div className="flex items-center justify-between">
            <Button
              variant="ghost"
              onClick={() => { setUseRecovery((v) => !v); setError(null); setTotpCode(""); setRecoveryCode("") }}
              className="h-11 sm:h-8 text-sm sm:text-xs text-muted-foreground hover:text-foreground transition-colors px-0"
            >
              {useRecovery ? "Use authenticator app instead" : "Use a recovery code instead"}
            </Button>
            <Button
              variant="ghost"
              onClick={() => { setMfaToken(null); setTotpCode(""); setRecoveryCode(""); setUseRecovery(false); setError(null) }}
              className="h-11 sm:h-8 text-sm sm:text-xs text-muted-foreground hover:text-foreground transition-colors px-0"
            >
              Back to login
            </Button>
          </div>
        </div>
      </div>
    )
  }

  function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    loginMutation.mutate()
  }

  return (
    <div className="space-y-5 sm:rounded-xl sm:border sm:border-border/60 sm:bg-card sm:p-6">
      <div>
        <h2 className="text-xl sm:text-base font-semibold text-foreground">Sign in</h2>
        <p className="text-sm text-muted-foreground mt-0.5">Enter your credentials to continue</p>
      </div>

      <form onSubmit={handleSubmit} className="space-y-4">
        {/* id, name and "username" are what password managers fill by. */}
        <Field label="Email" id="email">
          <input
            id="email"
            name="email"
            type="email"
            autoComplete="username"
            required
            placeholder="you@example.com"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            className="w-full h-12 sm:h-9 rounded-md border border-border/60 bg-muted/20 px-3 text-base sm:text-sm text-foreground placeholder:text-muted-foreground/50 focus:outline-none focus:ring-2 focus:ring-ring/50 transition-shadow"
          />
        </Field>
        <Field label="Password" id="password">
          <PasswordInput
            id="password"
            name="password"
            autoComplete="current-password"
            required
            placeholder="••••••••"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="w-full h-12 sm:h-9 rounded-md border border-border/60 bg-muted/20 px-3 text-base sm:text-sm text-foreground placeholder:text-muted-foreground/50 focus:outline-none focus:ring-2 focus:ring-ring/50 transition-shadow"
          />
        </Field>

        {error && (
          <p role="alert" className="text-sm sm:text-xs text-destructive bg-destructive/10 border border-destructive/20 rounded-md px-3 py-2">
            {error}
          </p>
        )}

        <Button
          type="submit"
          disabled={loginMutation.isPending}
          className="w-full h-12 sm:h-9 rounded-md bg-primary text-primary-foreground text-base sm:text-sm font-medium hover:bg-primary/90 disabled:opacity-60 disabled:cursor-not-allowed transition-colors flex items-center justify-center gap-2"
        >
          {loginMutation.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          Sign in
        </Button>
      </form>

      <p className="text-center text-sm sm:text-xs text-muted-foreground">
        Don&apos;t have an account?{" "}
        <Link to="/register" search={{}} className="text-primary hover:underline underline-offset-4">
          Create one
        </Link>
      </p>
    </div>
  )
}

function Field({ label, id, children }: { label: string; id: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-2 sm:gap-3">
      <label htmlFor={id} className="text-sm sm:text-xs font-medium text-muted-foreground">{label}</label>
      {children}
    </div>
  )
}
