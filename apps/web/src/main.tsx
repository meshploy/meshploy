import "./lib/zod-config"
import { StrictMode } from "react"
import { createRoot } from "react-dom/client"
import { RouterProvider, createRouter } from "@tanstack/react-router"
import { QueryCache, QueryClient, QueryClientProvider } from "@tanstack/react-query"
import type { AnyRoute } from "@tanstack/react-router"
import { routeTree } from "./routeTree.gen"
import { Route as consoleLayout } from "./routes/_app"
import { eeRoutes } from "@/ee"
import { useAuthStore } from "@/store/auth-store"
import { returnHere } from "@/lib/safe-next"
import { ApiError } from "@/lib/api/core"
import "./index.css"

// An edition's routes join the generated tree before the router reads it.
const extra = eeRoutes({ root: routeTree, console: consoleLayout })
const addTo = (parent: AnyRoute, routes: AnyRoute[] = []) => {
  if (routes.length > 0) parent.addChildren([...((parent.children as AnyRoute[] | undefined) ?? []), ...routes])
}
addTo(consoleLayout, extra.console)
addTo(routeTree, extra.root)

const router = createRouter({ routeTree })

const queryClient = new QueryClient({
  queryCache: new QueryCache({
    onError: (error) => {
      // A refusal may be a workspace they were just removed from.
      if (error instanceof ApiError && error.status === 403) queryClient.invalidateQueries({ queryKey: ["orgs"] })
      // A session that ran out: sign in again and come back to this page.
      // Without next, a page with its own way back (a CLI or an assistant
      // asking for approval) would be left for the dashboard, because this
      // runs first and takes the page away before it can.
      if (error instanceof Error && "status" in error && (error as { status: number }).status === 401) {
        useAuthStore.getState().clearAuth()
        router.navigate({ to: "/login", search: { next: returnHere(router.state.location.href) } })
      }
    },
  }),
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      retry: (count, err: unknown) => {
        if (err instanceof Error && "status" in err) {
          const status = (err as { status: number }).status
          if (status === 401 || status === 403) return false
        }
        return count < 2
      },
    },
  },
})

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router
  }
}

async function bootstrap() {
  if (import.meta.env.VITE_DEMO_MODE === "true") {
    const { worker } = await import("./mocks/browser")
    await worker.start({ onUnhandledRequest: "warn" })
    // A sign-in this browser kept from a real API at this address is nobody the
    // demo knows, and would be shown the demo as a member.
    const { DEMO_TOKEN, DEMO_USER_ID } = await import("./mocks/data")
    const { token, userId, setAuth } = useAuthStore.getState()
    if (token && userId !== DEMO_USER_ID) setAuth(DEMO_TOKEN, DEMO_USER_ID)
    // Signal to Playwright (and any other automation) that MSW is active
    ;(window as Window & { __MSW_READY__?: true }).__MSW_READY__ = true
  }

  const root = document.getElementById("root")!
  createRoot(root).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </StrictMode>
  )
}

bootstrap()
