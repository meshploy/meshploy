import { useEffect } from "react"
import { createFileRoute, Outlet, redirect, useNavigate, useRouterState } from "@tanstack/react-router"
import { useUIStore } from "@/store/ui-store"
import { AppSidebar } from "@/components/layout/app-sidebar"
import { Topbar } from "@/components/layout/topbar"
import { TabBar } from "@/components/layout/tab-bar"
import { DBExplorer } from "@/components/explorer/db-explorer"
import { NodeTerminal } from "@/components/terminal/node-terminal"
import { ServiceTerminal } from "@/components/terminal/service-terminal"
import { returnHere } from "@/lib/safe-next"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { useTabStore, type SessionTab, type ExplorerPayload, type TerminalPayload, type ServiceTerminalPayload } from "@/store/tab-store"
import { cn } from "@/lib/utils"
import { useQuery } from "@tanstack/react-query"
import { orgs as orgsApi, auth } from "@/lib/api"
import { toOrg } from "@/lib/api/orgs"
import { HelpDrawer } from "@/help/help-drawer"
import { ReauthDialog } from "@/components/auth/reauth-dialog"
import { LostWorkspace } from "@/components/layout/lost-workspace"
import { useHelp } from "@/help/store"

export const Route = createFileRoute("/_app")({
  beforeLoad: async ({ location }) => {
    const { token } = useAuthStore.getState()
    // Signed out: sign in, then come back to the page that was opened.
    if (!token) throw redirect({ to: "/login", search: { next: returnHere(location.href) } })

    // A gateway with no domain cannot run most of the console: every template
    // needs a subdomain, routes need a hostname, and workers join through
    // headscale.<domain>. Gate once here rather than letting each feature fail
    // on its own - a console whose main paths error is worse than one that says
    // what is missing.
    //
    // Failure to reach the endpoint is deliberately not a gate. The console
    // should not become unreachable because a status call timed out; the
    // features that need a domain will report it themselves.
    try {
      const status = await auth.status()
      if (status.setup_required) throw redirect({ to: "/setup-required" })
    } catch (e) {
      if (e && typeof e === "object" && "to" in e) throw e
    }
  },
  component: AppLayout,
})

function AppLayout() {
  const { mobileNavOpen, setMobileNavOpen } = useUIStore()
  const { tabs, activeTabId, setActiveTab } = useTabStore()
  const pathname = useRouterState({ select: state => state.location.pathname })
  // The help drawer sits beside the page on a wide screen, so the page makes room.
  const helpOpen = useHelp((s) => s.open)
  useEffect(() => { setActiveTab(null) }, [pathname, setActiveTab])
  useEffect(() => {
    const wideScreen = window.matchMedia("(min-width: 761px)")
    const closeOnDesktop = () => { if (wideScreen.matches) setMobileNavOpen(false) }
    wideScreen.addEventListener("change", closeOnDesktop)
    return () => wideScreen.removeEventListener("change", closeOnDesktop)
  }, [setMobileNavOpen])
  useEffect(() => {
    if (!mobileNavOpen) return
    document.querySelector<HTMLAnchorElement>(".global-sidebar a")?.focus()
    const close = (event: KeyboardEvent) => { if (event.key === "Escape") { setMobileNavOpen(false); requestAnimationFrame(() => document.querySelector<HTMLButtonElement>('[aria-label="Open navigation"]')?.focus()) } }
    document.addEventListener("keydown", close)
    return () => document.removeEventListener("keydown", close)
  }, [mobileNavOpen, setMobileNavOpen])
  const token = useAuthStore((s) => s.token)!
  const userId = useAuthStore((s) => s.userId)!
  const { currentOrg, setCurrentRole, setOrgs } = useOrgStore()
  const navigate = useNavigate()

  // The workspaces this person is in, read again on coming back to the tab
  // and when the API refuses a page (main.tsx): one they were removed from goes,
  // and with none left there is nothing to show but their account.
  const { data: remaining } = useQuery({ queryKey: ["orgs"], queryFn: () => orgsApi.list(token), enabled: !!token, staleTime: 0, select: (list) => list.map(toOrg) })
  // The one they were in, gone while others remain: they choose where to go on.
  const lost = remaining?.length && currentOrg && !remaining.some((o) => o.id === currentOrg.id) ? currentOrg : null
  useEffect(() => {
    if (!remaining) return
    // Not setOrgs, which would move to another at once: the lost one stays
    // current, for the card that says they were removed and lets them choose.
    if (lost) useOrgStore.setState({ orgs: remaining })
    else setOrgs(remaining)
  }, [remaining, lost, setOrgs])
  const homeless = remaining?.length === 0 && !pathname.startsWith("/account")
  useEffect(() => { if (homeless) navigate({ to: "/no-workspace" }) }, [homeless, navigate])

  // Keep currentRole in sync with the server. staleTime of 5 min - no need to
  // re-fetch on every navigation, but refreshes after an org switch (currentRole
  // is set to null by setCurrentOrg, which invalidates this query key).
  useQuery({
    queryKey: ["my-org-role", currentOrg?.id, userId],
    queryFn: async () => {
      const members = await orgsApi.listMembers(currentOrg!.id, token)
      const me = members.find((m) => m.user_id === userId)
      const role = (me?.role ?? "member") as "owner" | "admin" | "member"
      setCurrentRole(role)
      return role
    },
    enabled: !!currentOrg && !!token && !!userId,
    staleTime: 5 * 60 * 1000,
  })

  return (
    <div className="console-shell flex h-full">
      {mobileNavOpen && <button className="fixed inset-0 z-60 bg-background/80 backdrop-blur-sm md:hidden" aria-label="Close navigation" onClick={() => setMobileNavOpen(false)} />}
      <AppSidebar />
      <ReauthDialog />
      <div inert={mobileNavOpen ? true : undefined} className={cn("flex flex-col flex-1 min-w-0 overflow-hidden", helpOpen && "lg:pr-[440px]")}>
        <Topbar />
        {import.meta.env.VITE_DEMO_MODE === "true" && <div className="console-demo-banner"><span><strong>Demo workspace</strong> · Changes stay in this browser session. No infrastructure is connected.</span><button onClick={() => window.location.reload()}>Reset demo</button></div>}
        <TabBar />
        <main className="flex-1 overflow-hidden flex flex-col min-h-0">
          <div className={cn("console-route flex-1 overflow-y-auto", activeTabId !== null && !lost && "hidden")}>
            {lost ? <LostWorkspace lost={lost} remaining={remaining!} /> : <Outlet />}
          </div>
          {tabs.map((tab) => (
            <div key={tab.id} className={cn("flex-1 overflow-hidden", (activeTabId !== tab.id || lost) && "hidden")}>
              <SessionContent tab={tab} />
            </div>
          ))}
        </main>
      </div>
      <HelpDrawer />
    </div>
  )
}

function SessionContent({ tab }: { tab: SessionTab }) {
  if (tab.type === "explorer") {
    const payload = tab.payload as ExplorerPayload
    return <DBExplorer projectId={payload.projectId} serviceId={payload.serviceId} />
  }
  if (tab.type === "terminal") {
    const payload = tab.payload as TerminalPayload
    return <NodeTerminal payload={payload} />
  }
  if (tab.type === "service-terminal") {
    const payload = tab.payload as ServiceTerminalPayload
    return <ServiceTerminal payload={payload} />
  }
  return null
}

