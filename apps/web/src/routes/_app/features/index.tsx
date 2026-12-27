import { useEffect, type ReactNode } from "react"
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { ArrowRight, GitPullRequest, Loader2, ServerCrash, Workflow } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { HelpButton } from "@/help/help-button"
import { ApiError, features as featuresApi, type WorkspaceFeature, type WorkspaceFeatureKey } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgRole, useOrgStore } from "@/store/org-store"

// What a workspace uses only once an owner or admin turns it on. Off, the
// feature is nowhere else in the console.

export const Route = createFileRoute("/_app/features/")({
  component: FeaturesPage,
})

const ABOUT: Record<WorkspaceFeatureKey, {
  icon: React.ElementType
  title: string
  what: string
  needs: string
  /** What uses it, one and many, and how to stop it doing so. */
  users: [one: string, many: string]
  free: string
  userLink: (id: string, name: string) => ReactNode
  next: ReactNode
  nextNote?: string
}> = {
  runners: {
    icon: Workflow,
    title: "CI runners",
    what: "GitHub Actions jobs run on your own machines. Each job gets a fresh runner that is removed when it ends.",
    needs: "A GitHub organisation you manage, and a machine that builds.",
    users: ["runner pool", "runner pools"],
    free: "Remove every pool to turn this off.",
    userLink: (id, name) => <Link key={id} to="/runners/$poolId" params={{ poolId: id }} className="text-primary hover:underline">{name}</Link>,
    next: <Button variant="outline" size="sm" render={<Link to="/runners" />}>Open Runners<ArrowRight className="size-3.5" /></Button>,
  },
  previews: {
    icon: GitPullRequest,
    title: "Pull request previews",
    what: "Each open pull request runs in a temporary copy of its project, at its own address, until it closes.",
    needs: "A project built from a GitHub repository through a GitHub App.",
    users: ["project", "projects"],
    free: "Turn previews off in every project's settings to turn this off.",
    userLink: (id, name) => <Link key={id} to="/projects/$id/settings" params={{ id }} hash="project-previews" className="text-primary hover:underline">{name}</Link>,
    next: <Button variant="outline" size="sm" render={<Link to="/projects" />}>Choose a project<ArrowRight className="size-3.5" /></Button>,
    nextNote: "Each project turns previews on in its own settings.",
  },
}

function FeaturesPage() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const role = useOrgRole()
  const navigate = useNavigate()
  useEffect(() => {
    if (role === "member") navigate({ to: "/" })
  }, [role, navigate])
  const { data, isPending, isError } = useQuery({
    queryKey: ["features", orgId],
    queryFn: () => featuresApi.list(orgId!, token),
    enabled: !!orgId && !!role && role !== "member",
    // What uses a feature changes on other pages.
    staleTime: 0,
  })

  return (
    <div className="console-page p-6 space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight flex items-center gap-2" aria-labelledby="page-title"><span id="page-title">Features</span><HelpButton topic="features" label="How features work" /></h1>
        <p className="text-sm text-muted-foreground mt-0.5">Extras this workspace can turn on. One that is off stays out of everyone's way.</p>
      </div>
      {isPending ? (
        <div className="flex items-center justify-center h-40 gap-2 text-muted-foreground"><Loader2 className="h-4 w-4 animate-spin" /><span className="text-sm">Loading features…</span></div>
      ) : isError ? (
        <div className="flex flex-col items-center justify-center h-40 gap-3 text-muted-foreground"><ServerCrash className="h-8 w-8 text-destructive/60" /><p className="text-sm">Failed to load features</p></div>
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {data.filter((f) => ABOUT[f.key]).map((f) => <FeatureCard key={f.key} feature={f} orgId={orgId!} token={token} />)}
        </div>
      )}
    </div>
  )
}

function FeatureCard({ feature, orgId, token }: { feature: WorkspaceFeature; orgId: string; token: string }) {
  const qc = useQueryClient()
  const about = ABOUT[feature.key]
  const set = useMutation({
    mutationFn: (on: boolean) => featuresApi.set(orgId, feature.key, on, token),
    onSuccess: (org, on) => {
      qc.setQueryData(["org", orgId], org)
      qc.setQueryData<WorkspaceFeature[]>(["features", orgId], (list) => list?.map((f) => f.key === feature.key ? { ...f, enabled: on } : f))
    },
    // Refused because something began to use it: say what.
    onError: () => qc.invalidateQueries({ queryKey: ["features", orgId] }),
  })
  const users = feature.used_by
  const named = users.slice(0, 3)
  const id = `feature-${feature.key}`
  return (
    <section aria-labelledby={id} data-testid={id} className="quiet-surface flex flex-col gap-4 rounded-xl border border-border bg-card p-5">
      <div className="flex items-start justify-between gap-4">
        <div className="flex min-w-0 items-start gap-3">
          <about.icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          <div>
            <h2 id={id} className="text-sm font-semibold">{about.title}</h2>
            <p className="mt-1 text-sm text-muted-foreground">{about.what}</p>
          </div>
        </div>
        <Switch checked={feature.enabled} disabled={set.isPending || (feature.enabled && users.length > 0)} onCheckedChange={(on) => set.mutate(on)} aria-label={about.title} aria-describedby={`${id}-state`} />
      </div>
      <div id={`${id}-state`} className="space-y-1 pl-7 text-xs text-muted-foreground">
        {users.length > 0 ? (
          <>
            <p>
              Used by {users.length} {about.users[users.length === 1 ? 0 : 1]}:{" "}
              {named.map((u, i) => <span key={u.id}>{i > 0 && ", "}{about.userLink(u.id, u.name)}</span>)}
              {users.length > named.length && ` and ${users.length - named.length} more`}
            </p>
            <p>{about.free}</p>
          </>
        ) : feature.enabled ? <p>{about.nextNote ?? "Not used yet."}</p>
          : <p>Needs: {about.needs}</p>}
      </div>
      {set.isError && <p role="alert" className="pl-7 text-xs text-destructive">{set.error instanceof ApiError ? set.error.message : "Could not change this"}</p>}
      {feature.enabled && <div className="mt-auto pl-7">{about.next}</div>}
    </section>
  )
}
