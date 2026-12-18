import { Link, useNavigate } from "@tanstack/react-router"
import { useEffect, useState } from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import { Check, CheckCircle2, Copy, EllipsisVertical, Ellipsis, Loader2, Smartphone, XCircle } from "lucide-react"
import { ApiError, auth, nodes, system } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { Button } from "@/components/ui/button"
import { SegmentedControl } from "@/components/ui/segmented-control"
import { useMe } from "./use-me"

// Made for a phone first: no box around the page, text at reading size and
// controls a thumb can hit. From sm up it is the sign-in pages' card.
const card = "space-y-6 sm:rounded-xl sm:border sm:border-border/60 sm:bg-card sm:p-6"
const tall = "w-full h-12 text-base sm:h-10 sm:text-sm"
const body = "text-base leading-relaxed sm:text-sm"

function Title({ icon, title, text }: { icon: React.ReactNode; title: string; text: React.ReactNode }) {
  return (
    <div className="space-y-2">
      <h2 className="flex items-start gap-2.5 text-xl font-semibold leading-snug text-balance text-foreground sm:text-base">
        <span className="mt-1 shrink-0 sm:mt-0.5 [&_svg]:size-5">{icon}</span>
        {title}
      </h2>
      <p className={`${body} text-muted-foreground`}>{text}</p>
    </div>
  )
}

/** The sign-in page, returning to the confirmation with the same key. */
export function joinPhoneSignIn(key: string) {
  return `/login?next=${encodeURIComponent(`/join-phone?key=${encodeURIComponent(key)}`)}`
}

type Phone = "android" | "iphone"

/** What to do on the phone, up to the moment Tailscale's app opens the browser. */
export function JoinPhoneGuide() {
  const [phone, setPhone] = useState<Phone>(/iPhone|iPad/.test(navigator.userAgent) ? "iphone" : "android")
  const info = useQuery({ queryKey: ["login-info"], queryFn: system.loginInfo })
  const server = info.data?.headscale_url
  return (
    <div className={card}>
      <Title icon={<Smartphone className="text-primary" />} title="Add your phone to the network"
        text="On your phone, once an admin has allowed it. You have a day from then." />
      <SegmentedControl<Phone> value={phone} onValueChange={setPhone} className="flex w-full text-base sm:text-sm [&>button]:min-h-11 [&>button]:flex-1 [&>button]:justify-center"
        options={[{ value: "android", label: "Android" }, { value: "iphone", label: "iPhone" }]} />
      <ol className={`list-decimal space-y-5 pl-6 text-foreground marker:text-muted-foreground ${body}`}>
        <li>Install <strong>Tailscale</strong> from {phone === "android" ? "Google Play" : "the App Store"}.</li>
        <li>
          Copy this server address.
          {server ? <ServerAddress value={server} /> : (
            <p className="mt-2 text-muted-foreground">{info.isLoading ? "Loading…" : "This server has no mesh address. Ask your admin."}</p>
          )}
        </li>
        <li>
          {phone === "android"
            ? <>In Tailscale, open Settings, then Accounts, then the menu <EllipsisVertical aria-label="with three dots" className="inline size-4 align-[-2px]" />, and choose <strong>Use an alternate server</strong>.</>
            : <>In Tailscale, tap the account icon, then Log in, then the menu <Ellipsis aria-label="with three dots" className="inline size-4 align-[-2px]" />, and choose <strong>Use custom coordination server</strong>.</>}
          {" "}Paste the address.
        </li>
        <li>Your browser opens back here. Sign in with the account your admin chose, and confirm.</li>
      </ol>
    </div>
  )
}

function ServerAddress({ value }: { value: string }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    } catch {
      // Nothing to fall back to; the address is on screen to select.
    }
  }
  return (
    <div className="mt-2 -ml-6 space-y-2 sm:ml-0">
      <p className="select-all break-all rounded-lg border border-border/60 bg-muted/20 px-3 py-3 font-mono text-sm">{value}</p>
      <Button variant="outline" className={tall} onClick={copy}>
        {copied ? <Check /> : <Copy />}
        {copied ? "Copied" : "Copy address"}
      </Button>
    </div>
  )
}

/**
 * Where Tailscale's app sends the browser. It asks before adding anything: the
 * key may have come in a link from someone else, and would put their device on
 * the network as the person signed in here.
 */
export function JoinPhoneConfirm({ joinKey }: { joinKey: string }) {
  const navigate = useNavigate()
  const token = useAuthStore((s) => s.token)!
  const clearAuth = useAuthStore((s) => s.clearAuth)
  const resetOrg = useOrgStore((s) => s.reset)
  const me = useMe()
  const allowed = useQuery({ queryKey: ["phone-allowed"], queryFn: () => nodes.phoneAllowed(token) })
  const join = useMutation({ mutationFn: () => nodes.joinPhone(joinKey, token) })

  // A session that ran out: sign in again and return.
  const failed = me.error ?? allowed.error ?? join.error
  const signedOut = failed instanceof ApiError && failed.status === 401
  useEffect(() => {
    if (!signedOut) return
    clearAuth()
    navigate({ href: joinPhoneSignIn(joinKey) })
  }, [signedOut, clearAuth, navigate, joinKey])
  if (signedOut) return null

  // The browser keeps its session, so the way to another account is here.
  const switchAccount = () => {
    auth.logout(token).catch(() => {})
    clearAuth()
    resetOrg()
    navigate({ href: joinPhoneSignIn(joinKey) })
  }
  const email = me.data && <span className="break-words font-medium text-foreground">{me.data.email}</span>

  if (join.data) {
    return (
      <div className={card}>
        <Title icon={<CheckCircle2 className="text-primary" />} title="This phone is on the network"
          text="Keep Tailscale on to reach your internal addresses. You can close this page." />
        <div className="flex items-center justify-between gap-3 rounded-lg border border-border/60 bg-muted/20 px-4 py-3 text-base sm:text-sm">
          <span className="min-w-0 break-words font-medium text-foreground">{join.data.name}</span>
          <span className="shrink-0 font-mono text-sm text-muted-foreground">{join.data.tailscale_ip}</span>
        </div>
      </div>
    )
  }
  if (allowed.isLoading || me.isLoading) {
    return (
      <div className={card}>
        <p className="flex items-center justify-center gap-2 text-base text-muted-foreground sm:text-sm">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          Checking your account…
        </p>
      </div>
    )
  }
  if (allowed.data && !allowed.data.allowed) {
    return (
      <div className={card}>
        <Title icon={<XCircle className="text-muted-foreground" />} title="No phone is expected for this account"
          text={<>You are signed in as {email ?? "someone"}. Sign in with the account your admin chose, or ask them to allow a phone for this one.</>} />
        <div className="grid gap-2">
          <Button className={tall} onClick={switchAccount}>Use another account</Button>
          <Button variant="outline" className={tall} disabled={allowed.isFetching} onClick={() => allowed.refetch()}>
            {allowed.isFetching && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            Check again
          </Button>
        </div>
      </div>
    )
  }
  return (
    <div className={card}>
      <Title icon={<Smartphone className="text-primary" />} title="Add this phone to the network?"
        text={<>It joins as yours{email && <>, {email}</>}, and reaches what your machines may reach.</>} />
      <p className={`${body} text-muted-foreground`}>
        Continue only if the Tailscale app on this phone just brought you here. If you followed a link someone sent you, close this page: it would add their device as yours.
      </p>
      {join.error && (
        <p role="alert" className="text-sm text-destructive bg-destructive/10 border border-destructive/20 rounded-md px-3 py-2">
          {join.error.message}
        </p>
      )}
      <div className="space-y-2">
        <Button className={tall} disabled={join.isPending} onClick={() => join.mutate()}>
          {join.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          Add this phone
        </Button>
        <Button variant="outline" className={tall} disabled={join.isPending} onClick={switchAccount}>Use another account</Button>
      </div>
      <Link to="/join-phone" search={{}} className="flex min-h-11 items-center justify-center text-base text-muted-foreground underline-offset-4 hover:text-foreground hover:underline sm:min-h-0 sm:text-xs">Show the steps again</Link>
    </div>
  )
}
