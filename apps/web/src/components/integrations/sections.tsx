import { useFeatures } from "@/lib/use-features"
import { runners as runnersApi, startInstall } from "@/lib/api"
import type { ReactNode } from "react"
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription } from "@/components/ui/dialog"
import { useSearch, useNavigate, Link } from "@tanstack/react-router"
import { createContext, useContext, useEffect, useState } from "react"
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query"
import { Bell, Box, Globe, GitBranch, HardDrive, Loader2, Mail, Pencil, Plus, Trash2, Download, RefreshCw, Workflow } from "lucide-react"
import { EventPicker } from "@/components/notifications/event-picker"
import { DeliveryLogDialog, DeliveryStatus, TestChannelButton, TestEmailProviderButton } from "@/components/notifications/delivery-log"
import { Input } from "@/components/ui/input"
import { Badge } from "@/components/ui/badge"
import { Button, buttonVariants } from "@/components/ui/button"
import {
  gitIntegrations as gitApi,
  registries as registriesApi,
  storage as storageApi,
  dnsProviders as dnsApi,
  notifications as notificationsApi,
  emailConfig as emailConfigApi,
  type ApiDNSProvider,
  type ApiGitIntegration,
  type ApiRegistryIntegration,
  type ApiStorageIntegration,
  type ApiNotificationChannel,
  type ApiOrgEmailConfig,
} from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { formatRelativeTime } from "@/lib/utils"

/**
 * The integration categories, one route each under /integrations. Each export
 * is a whole tab, read by its route file.
 */
const PROVIDER_LABELS: Record<string, string> = {
  ghcr: "GitHub Container Registry",
  dockerhub: "Docker Hub",
  ecr: "Amazon ECR",
  gcr: "Google Container Registry",
  custom: "Private Registry",
  builtin: "Built-in Registry",
  s3: "Amazon S3",
  r2: "Cloudflare R2",
  minio: "MinIO",
  slack: "Slack",
  discord: "Discord",
  webhook: "Webhook",
  email: "Email",
  github: "GitHub",
  gitlab: "GitLab",
  gitea: "Gitea",
  bitbucket: "Bitbucket",
  cloudflare: "Cloudflare",
}


function useOrgToken() {
  return { token: useAuthStore((s) => s.token)!, orgId: useOrgStore((s) => s.currentOrg?.id)! }
}

export function RegistriesTab() {
  return <RegistrySection {...useOrgToken()} />
}

export function StorageTab() {
  return <StorageSection {...useOrgToken()} />
}

export function DNSProvidersTab() {
  return <DNSProvidersSection {...useOrgToken()} />
}

export function NotificationsTab() {
  return <NotificationsSection {...useOrgToken()} />
}

export function EmailProviderTab() {
  return <EmailProviderSection {...useOrgToken()} />
}

// ─── Git section ──────────────────────────────────────────────────────────────

export function GitSourcesTab() {
  const { token, orgId } = useOrgToken()
  const qc = useQueryClient()
  const navigate = useNavigate()

  // The providers' connect flows come back here with how it went.
  const search = useSearch({ strict: false }) as Record<string, string>
  useEffect(() => {
    if (search.github_setup === "done" || search.github === "connected" || search.gitlab === "connected" || search.gitea === "connected" || search.bitbucket === "connected") {
      qc.invalidateQueries({ queryKey: ["git-integrations", orgId] })
      navigate({ to: "/integrations/git", replace: true })
    }
  }, [search.github_setup, search.github, search.gitlab, search.gitea, search.bitbucket, orgId, qc, navigate])

  const { data: gitList = [], isLoading: gitLoading } = useQuery({
    queryKey: ["git-integrations", orgId],
    queryFn: () => gitApi.list(orgId, token).then((r) => r ?? []),
    enabled: !!orgId,
  })

  const gitDeleteMutation = useMutation({
    mutationFn: (id: string) => gitApi.delete(orgId, id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["git-integrations", orgId] }),
  })

  return (
    <section id="integration-git" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<GitBranch className="h-4 w-4" />}
          title="Git Sources"
          description="Connect GitHub, GitLab, or Gitea to deploy from repositories"
        />
        <Link
          to="/integrations/new"
          search={{ category: "git" }}
          className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
        >
          <Plus className="size-4" />Add source
        </Link>
      </div>

      {gitLoading ? (
        <LoadingRow />
      ) : gitList.length === 0 ? (
        <EmptyState icon={<GitBranch className="h-7 w-7" />} title="No git sources connected" description="Connect GitHub, GitLab, or Gitea to enable repository-based deployments">
          <Link
            to="/integrations/new"
            search={{ category: "git" }}
            className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
          >
            <Plus className="size-4" />Add source
          </Link>
        </EmptyState>
      ) : (
        <IntegrationTable>
          {gitList.map((g) => (
            <GitIntegrationCard
              key={g.id}
              integration={g}
              orgId={orgId}
              token={token}
              onDelete={() => gitDeleteMutation.mutateAsync(g.id)}
              isDeleting={gitDeleteMutation.isPending && gitDeleteMutation.variables === g.id}
            />
          ))}
        </IntegrationTable>
      )}
    </section>
  )
}

/**
 * The GitHub Apps that register CI runners. They cannot read code, so they
 * are no git source: a tab of their own, where they are seen, installed and
 * removed. Runners themselves are set up on the Runners page.
 */
export function RunnerAppsTab() {
  const { token, orgId } = useOrgToken()
  const qc = useQueryClient()
  const { data: apps = [], isLoading } = useQuery({ queryKey: ["runner-apps", orgId], queryFn: () => runnersApi.apps(orgId, token), enabled: !!orgId })
  const { data: pools = [] } = useQuery({ queryKey: ["runner-pools", orgId], queryFn: () => runnersApi.pools(orgId, token), enabled: !!orgId && apps.length > 0 })
  const remove = useMutation({
    mutationFn: (id: string) => gitApi.delete(orgId, id, token),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["runner-apps", orgId] }); qc.invalidateQueries({ queryKey: ["runner-pools", orgId] }) },
  })
  const [installing, setInstalling] = useState("")
  const { runners: on } = useFeatures()

  return (
    <section id="integration-runners" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<Workflow className="h-4 w-4" />}
          title="CI runners"
          description="GitHub Apps that register runners on this workspace's machines. They manage self-hosted runners only and cannot read code"
        />
        {on && <Link to="/integrations/new" search={{ category: "runners" }} className={buttonVariants({ variant: "default", className: "h-9 px-3" })}><Plus className="size-4" />Connect an organisation</Link>}
      </div>
      {isLoading ? <LoadingRow /> : apps.length === 0 ? (
        <EmptyState icon={<Workflow className="h-7 w-7" />} title="No organisations connected for runners" description={on ? "Connect a GitHub organisation to run its Actions jobs on this workspace's machines" : "CI runners are off in this workspace. An owner or admin turns them on under Features"}>
          {on && <Link to="/integrations/new" search={{ category: "runners" }} className={buttonVariants({ variant: "default", className: "h-9 px-3" })}><Plus className="size-4" />Connect an organisation</Link>}
        </EmptyState>
      ) : (
        <IntegrationTable>
          {apps.map(a => {
            const used = pools.filter(p => p.git_integration_id === a.id).length
            return (
              <IntegrationRow key={a.id} name={a.name} provider="github" status={a.connected ? "Connected" : "Action required"}
                details={a.connected ? (used ? `${used} ${used === 1 ? "pool" : "pools"}` : "No pools yet") : "Not installed on GitHub yet"}
                actions={<>
                  {!a.connected && a.gh_app_slug && (
                    <Button variant="outline" size="sm" disabled={!!installing} onClick={async () => {
                      setInstalling(a.id)
                      try { await startInstall(orgId, a, token) } catch { setInstalling("") }
                    }}>{installing === a.id ? <Loader2 className="size-3 animate-spin" /> : <Download className="size-3" />}Install app</Button>
                  )}
                  {a.connected && <Link to="/runners" className={buttonVariants({ variant: "ghost", size: "sm" })}>Pools</Link>}
                  <DisconnectButton name={a.name} onDelete={() => remove.mutateAsync(a.id)} pending={remove.isPending && remove.variables === a.id} />
                </>} />
            )
          })}
        </IntegrationTable>
      )}
    </section>
  )
}

// ─── Registry section ─────────────────────────────────────────────────────────

function RegistrySection({ orgId, token }: { orgId: string; token: string }) {
  const qc = useQueryClient()

  const { data: list = [], isLoading } = useQuery({
    queryKey: ["registry-integrations", orgId],
    queryFn: () => registriesApi.list(orgId, token).then((r) => r ?? []),
    enabled: !!orgId,
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => registriesApi.delete(orgId, id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["registry-integrations", orgId] }),
  })

  return (
    <section id="integration-registries" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<Box className="h-4 w-4" />}
          title="Container Registries"
          description="Pull and push images from private and public registries"
        />
        <Link
          to="/integrations/new"
          search={{ category: "registry" }}
          className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
        >
          <Plus className="size-4" />Add registry
        </Link>
      </div>

      {isLoading ? (
        <LoadingRow />
      ) : list.length === 0 ? (
        <EmptyState
          icon={<Box className="h-7 w-7" />}
          title="No registries connected"
          description="Add a registry to pull private images during deployments"
        >
          <Link
            to="/integrations/new"
            search={{ category: "registry" }}
            className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
          >
            <Plus className="size-4" />Add registry
          </Link>
        </EmptyState>
      ) : (
        <IntegrationTable>
          {list.map((reg) => (
            <RegistryCard
              key={reg.id}
              registry={reg}
              onDelete={() => deleteMutation.mutateAsync(reg.id)}
              isDeleting={deleteMutation.isPending}
            />
          ))}
        </IntegrationTable>
      )}
    </section>
  )
}

// ─── Storage section ──────────────────────────────────────────────────────────

function StorageSection({ orgId, token }: { orgId: string; token: string }) {
  const qc = useQueryClient()

  const { data: list = [], isLoading } = useQuery({
    queryKey: ["storage-integrations", orgId],
    queryFn: () => storageApi.list(orgId, token).then((r) => r ?? []),
    enabled: !!orgId,
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => storageApi.delete(orgId, id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["storage-integrations", orgId] }),
  })

  return (
    <section id="integration-storage" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<HardDrive className="h-4 w-4" />}
          title="Object Storage"
          description="Store database backups and build artifacts"
        />
        <Link
          to="/integrations/new"
          search={{ category: "storage" }}
          className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
        >
          <Plus className="size-4" />Add storage
        </Link>
      </div>

      {isLoading ? (
        <LoadingRow />
      ) : list.length === 0 ? (
        <EmptyState
          icon={<HardDrive className="h-7 w-7" />}
          title="No storage configured"
          description="Connect S3, R2, or MinIO to enable database backups"
        >
          <Link
            to="/integrations/new"
            search={{ category: "storage" }}
            className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
          >
            <Plus className="size-4" />Add storage
          </Link>
        </EmptyState>
      ) : (
        <IntegrationTable>
          {list.map((sto) => (
            <StorageCard
              key={sto.id}
              integration={sto}
              onDelete={() => deleteMutation.mutateAsync(sto.id)}
              isDeleting={deleteMutation.isPending && deleteMutation.variables === sto.id}
            />
          ))}
        </IntegrationTable>
      )}
    </section>
  )
}

// ─── DNS providers section ────────────────────────────────────────────────────

function DNSProvidersSection({ orgId, token }: { orgId: string; token: string }) {
  const qc = useQueryClient()

  const { data: list = [], isLoading } = useQuery({
    queryKey: ["dns-providers", orgId],
    queryFn: () => dnsApi.list(orgId, token).then((r) => r ?? []),
    enabled: !!orgId,
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => dnsApi.delete(orgId, id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["dns-providers", orgId] }),
  })

  const addLink = (
    <Link
      to="/integrations/new"
      search={{ category: "dns" }}
      className={buttonVariants({ variant: "default", className: "h-9 px-3" })}
    >
      <Plus className="size-4" />Add provider
    </Link>
  )

  return (
    <section id="integration-dns" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<Globe className="h-4 w-4" />}
          title="DNS Providers"
          description="Let Meshploy write an on-demand domain's records and issue its wildcard certificates"
        />
        {addLink}
      </div>

      {isLoading ? (
        <LoadingRow />
      ) : list.length === 0 ? (
        <EmptyState
          icon={<Globe className="h-7 w-7" />}
          title="No DNS providers connected"
          description="Connect Cloudflare so a domain kept there gets its records and certificates without you adding them by hand"
        >
          {addLink}
        </EmptyState>
      ) : (
        <IntegrationTable>
          {list.map((p) => (
            <DNSProviderCard
              key={p.id}
              provider={p}
              orgId={orgId}
              token={token}
              onDelete={() => deleteMutation.mutateAsync(p.id)}
              isDeleting={deleteMutation.isPending && deleteMutation.variables === p.id}
            />
          ))}
        </IntegrationTable>
      )}
    </section>
  )
}

function DNSProviderCard({ provider, orgId, token, onDelete, isDeleting }: {
  provider: ApiDNSProvider
  orgId: string
  token: string
  onDelete: () => Promise<unknown>
  isDeleting: boolean
}) {
  const qc = useQueryClient()
  const check = useMutation({
    mutationFn: () => dnsApi.check(orgId, provider.id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["dns-providers", orgId] }),
  })
  const zones = provider.zones ?? []
  const checked = provider.checked_at ? `checked ${formatRelativeTime(new Date(provider.checked_at))}` : ""
  const details = check.isError
    ? <span className="text-destructive">{check.error.message}</span>
    : [zones.join(", ") || "No zone it may edit", checked].filter(Boolean).join(" · ")
  return <IntegrationRow
    name={provider.name}
    provider={provider.kind}
    status={check.isError || zones.length === 0 ? "Action required" : "Connected"}
    details={details}
    actions={<>
      <Button variant="ghost" size="sm" onClick={() => check.mutate()} disabled={check.isPending} aria-label={`Check ${provider.name} again`}>
        {check.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <RefreshCw className="size-3.5" />}Check again
      </Button>
      <DisconnectButton name={provider.name} onDelete={onDelete} pending={isDeleting} />
    </>}
  />
}

// ─── Storage card ─────────────────────────────────────────────────────────────

function StorageCard({ integration, onDelete, isDeleting }: {
  integration: ApiStorageIntegration
  onDelete: () => Promise<unknown>
  isDeleting: boolean
}) {
  const meta = [integration.bucket, integration.region].filter(Boolean).join(" · ")
  return <IntegrationRow name={integration.name} provider={integration.provider} status="Configured" details={meta} actions={<DisconnectButton name={integration.name} onDelete={onDelete} pending={isDeleting} />} />
}

// ─── Registry card ────────────────────────────────────────────────────────────

function RegistryCard({ registry, onDelete, isDeleting }: {
  registry: ApiRegistryIntegration
  onDelete: () => Promise<unknown>
  isDeleting: boolean
}) {
  const label = PROVIDER_LABELS[registry.provider] ?? registry.provider
  const meta = registry.namespace || registry.endpoint || ""

  return <IntegrationRow name={registry.name} provider={registry.provider} status={registry.provider === "builtin" ? "Built-in" : "Configured"} details={meta || label} actions={registry.provider !== "builtin" ? <DisconnectButton name={registry.name} onDelete={onDelete} pending={isDeleting} /> : <span className="text-xs text-muted-foreground">Managed by Meshploy</span>} />
}

// ─── Git integration card ─────────────────────────────────────────────────────

function GitIntegrationCard({ integration, orgId, token, onDelete, isDeleting }: {
  integration: ApiGitIntegration
  orgId: string
  token: string
  onDelete: () => Promise<unknown>
  isDeleting: boolean
}) {
  const [installing, setInstalling] = useState(false)
  const [reconnecting, setReconnecting] = useState(false)

  const { data: repos, error: reposError } = useQuery({
    queryKey: ["git-repos", orgId, integration.id],
    queryFn: () => import("@/lib/api").then(({ gitIntegrations }) =>
      gitIntegrations.repos(orgId, integration.id, token)
    ),
    staleTime: 5 * 60 * 1000,
    enabled: integration.connected,
    retry: false,
  })

  // OAuth token expired and no refresh token available - user must re-authorize.
  const needsReconnect = integration.connected && integration.auth_method === "oauth"
    && (reposError as { status?: number } | null)?.status === 401

  async function handleInstall() {
    setInstalling(true)
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) { setInstalling(false); window.removeEventListener("pageshow", onPageShow) }
    }
    window.addEventListener("pageshow", onPageShow)
    try {
      const { url } = await gitApi.installUrl(orgId, integration.id, token)
      window.location.href = url
    } catch {
      window.removeEventListener("pageshow", onPageShow)
      setInstalling(false)
    }
  }

  async function handleReconnect() {
    setReconnecting(true)
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) { setReconnecting(false); window.removeEventListener("pageshow", onPageShow) }
    }
    window.addEventListener("pageshow", onPageShow)
    try {
      const { auth_url } = await gitApi.oauthReconnect(orgId, integration.id, token)
      window.location.href = auth_url
    } catch {
      window.removeEventListener("pageshow", onPageShow)
      setReconnecting(false)
    }
  }

  const isPending = !integration.connected
  const isGHApp = integration.auth_method === "app"
  const isOAuth = integration.auth_method === "oauth"
  // A GitHub App setup GitHub never completed has no App to install; the
  // server removes these after an hour.
  const notCreated = isPending && isGHApp && !integration.gh_app_slug

  return <IntegrationRow name={integration.name} provider={integration.provider} status={notCreated ? "Not created" : isPending || needsReconnect ? "Action required" : "Connected"}
    details={<>{notCreated ? "GitHub never created this App. Removed automatically after an hour" : needsReconnect ? "Token expired" : isPending ? "Authorization incomplete" : repos !== undefined ? `${repos.length} repositories accessible` : reposError ? "Repository access unavailable" : "Checking repository access…"}</>}
    actions={<>
      {isPending && isGHApp && !notCreated && <Button variant="outline" size="sm" onClick={handleInstall} disabled={installing || !integration.gh_app_slug}>{installing ? <Loader2 className="size-3 animate-spin" /> : <Download className="size-3" />}Install app</Button>}
      {(isPending && isOAuth || needsReconnect) && <Button variant="outline" size="sm" onClick={handleReconnect} disabled={reconnecting}><RefreshCw className="size-3" />Re-authorize</Button>}
      <DisconnectButton name={integration.name} onDelete={onDelete} pending={isDeleting} />
    </>} />
}

// ─── Notifications section ────────────────────────────────────────────────────

function NotificationsSection({ orgId, token }: { orgId: string; token: string }) {
  const qc = useQueryClient()
  const navigate = useNavigate()

  const { data: list = [], isLoading } = useQuery({
    queryKey: ["notification-channels", orgId],
    queryFn: () => notificationsApi.list(orgId, token),
    enabled: !!orgId,
  })

  const deleteMutation = useMutation({
    mutationFn: (id: string) => notificationsApi.delete(orgId, id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["notification-channels", orgId] }),
  })

  const toggleMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      notificationsApi.update(orgId, id, { enabled }, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["notification-channels", orgId] }),
  })

  return (
    <section id="integration-notifications" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<Bell className="h-4 w-4" />}
          title="Notification Channels"
          description="Get alerted on deployments, node status changes, and backup results"
        />
        {isLoading
          ? <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" />
          : (
            <Button
              variant="default"
              onClick={() => navigate({ to: "/integrations/new", search: { category: "notifications" } })}
              className="h-9 px-3"
            >
              <Plus className="size-4" />Add channel
            </Button>
          )
        }
      </div>
      {!isLoading && list.length === 0 ? (
        <EmptyState
          icon={<Bell className="h-7 w-7" />}
          title="No notification channels"
          description="Add an email address or webhook to get notified on deployments and failures"
        />
      ) : (
        <IntegrationTable>
          {list.map((ch) => (
            <NotificationCard
              key={ch.id}
              channel={ch}
              onDelete={() => deleteMutation.mutateAsync(ch.id)}
              isDeleting={deleteMutation.isPending && deleteMutation.variables === ch.id}
              onToggle={(enabled) => toggleMutation.mutate({ id: ch.id, enabled })}
              isToggling={toggleMutation.isPending && toggleMutation.variables?.id === ch.id}
            />
          ))}
        </IntegrationTable>
      )}
    </section>
  )
}

function NotificationCard({ channel, onDelete, isDeleting, onToggle, isToggling }: {
  channel: ApiNotificationChannel
  onDelete: () => Promise<unknown>
  isDeleting: boolean
  onToggle: (enabled: boolean) => void
  isToggling: boolean
}) {
  const [editing, setEditing] = useState(false)
  const [log, setLog] = useState<{ open: boolean; focus?: string }>({ open: false })
  const destination =
    channel.type === "email" ? channel.config.address
    : channel.type === "slack" || channel.type === "discord" ? channel.config.webhook_url
    : channel.config.url

  return <>
    <IntegrationRow name={channel.name} provider={channel.type} status={channel.enabled ? "Enabled" : "Paused"} details={<><span className="block max-w-sm truncate">{destination}</span><span className="block text-xs">{channel.events.length} subscribed events{" · "}<DeliveryStatus channel={channel} onOpen={() => setLog({ open: true })} /></span></>} actions={<>
      <TestChannelButton channel={channel} onFailed={(d) => setLog({ open: true, focus: d.id })} />
      <Button variant="outline" size="sm" onClick={() => setEditing(true)}>Events</Button>
      <Button variant="outline" size="sm" onClick={() => onToggle(!channel.enabled)} disabled={isToggling}>{channel.enabled ? "Pause" : "Resume"}</Button>
      <DisconnectButton name={channel.name} onDelete={onDelete} pending={isDeleting} />
    </>} />
    <EditEventsDialog channel={channel} open={editing} onOpenChange={setEditing} />
    <DeliveryLogDialog channel={channel} open={log.open} focus={log.focus} onOpenChange={(open) => setLog((l) => ({ ...l, open }))} />
  </>
}

/**
 * Changing what an existing channel listens for.
 *
 * Without this a channel's events are fixed at creation, so the events added in
 * a release are unreachable for every channel made before it - the same shape
 * of problem as an event nothing could subscribe to.
 */
function EditEventsDialog({ channel, open, onOpenChange }: {
  channel: ApiNotificationChannel
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const qc = useQueryClient()
  const [events, setEvents] = useState<string[]>(channel.events)

  // Each opening, and a change to the channel while open, starts from its events.
  const source = open ? channel.events : null
  const [shown, setShown] = useState(source)
  if (source !== shown) {
    setShown(source)
    if (source) setEvents(source)
  }

  const save = useMutation({
    mutationFn: () => notificationsApi.update(orgId, channel.id, { events }, token),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["notification-channels", orgId] })
      onOpenChange(false)
    },
  })

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Events for {channel.name}</DialogTitle>
          <DialogDescription>Choose what this channel is told about.</DialogDescription>
        </DialogHeader>
        <EventPicker events={events} onChange={setEvents} />
        {save.isError && <p className="text-xs text-destructive">{(save.error as Error).message}</p>}
        <div className="flex justify-end gap-2 pt-2">
          <Button variant="ghost" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => save.mutate()} disabled={save.isPending || events.length === 0}>
            {save.isPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            Save
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}

// ─── Email provider section ───────────────────────────────────────────────────

function EmailProviderSection({ orgId, token }: { orgId: string; token: string }) {
  const qc       = useQueryClient()
  const navigate = useNavigate()

  const { data: cfg, isLoading } = useQuery({
    queryKey: ["email-config", orgId],
    queryFn: () => emailConfigApi.get(orgId, token).catch(() => null),
    enabled: !!orgId,
  })

  const deleteMutation = useMutation({
    mutationFn: () => emailConfigApi.delete(orgId, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["email-config", orgId] }),
  })

  return (
    <section id="integration-email" className="integration-category space-y-4">
      <div className="flex items-center justify-between">
        <SectionHeader
          icon={<Mail className="h-4 w-4" />}
          title="Email Provider"
          description="Outbound SMTP for email notification channels"
        />
        {!isLoading && !cfg && (
          <Button
            variant="default"
            onClick={() => navigate({ to: "/integrations/new", search: { category: "email" } })}
            className="h-9 px-3"
          >
            <Plus className="size-4" />Configure
          </Button>
        )}
      </div>

      {isLoading ? (
        <LoadingRow />
      ) : !cfg ? (
        <EmptyState
          icon={<Mail className="h-7 w-7" />}
          title="No email provider configured"
          description="Set up SMTP so email notification channels can send alerts"
        >
          <Button
            variant="default"
            onClick={() => navigate({ to: "/integrations/new", search: { category: "email" } })}
            className="h-9 px-3"
          >
            <Plus className="size-4" />Configure
          </Button>
        </EmptyState>
      ) : (
        <EmailProviderCard
          cfg={cfg}
          onEdit={() => navigate({ to: "/integrations/new", search: { category: "email" } })}
          onDelete={() => deleteMutation.mutateAsync()}
          isDeleting={deleteMutation.isPending}
        />
      )}
    </section>
  )
}

function EmailProviderCard({ cfg, onEdit, onDelete, isDeleting }: {
  cfg: ApiOrgEmailConfig
  onEdit: () => void
  onDelete: () => Promise<unknown>
  isDeleting: boolean
}) {
  return <IntegrationTable><IntegrationRow name={cfg.host} provider="email" status="Configured" details={<>{cfg.from_address}<span className="block text-xs">Port {cfg.port} · {cfg.use_tls ? "TLS" : "No TLS"}</span></>} actions={<>
    <TestEmailProviderButton />
    <Button variant="outline" size="sm" onClick={onEdit}><Pencil className="size-3" />Edit</Button>
    <DisconnectButton name={cfg.host} onDelete={onDelete} pending={isDeleting} />
  </>} /></IntegrationTable>
}

// ─── Shared primitives ────────────────────────────────────────────────────────

function ProviderIcon({ provider }: { provider: string }) {
  return (
    <div className="flex items-center justify-center accent-icon-tile shrink-0 text-xs font-bold uppercase">
      {({ github: "GH", gitlab: "GL", gitea: "GT", bitbucket: "BB", cloudflare: "CF" } as Record<string, string>)[provider] || provider.slice(0, 2)}
    </div>
  )
}

function SectionHeader({ icon, title, description }: { icon: React.ReactNode; title: string; description: string }) {
  return (
    <div className="flex items-center gap-2">
      <div className="text-muted-foreground">{icon}</div>
      <div>
        <h2 className="text-sm font-medium text-foreground">{title}</h2>
        <p className="text-xs text-muted-foreground">{description}</p>
      </div>
    </div>
  )
}

function EmptyState({ icon, title, description, children }: {
  icon: React.ReactNode
  title: string
  description: string
  children?: React.ReactNode
}) {
  return (
    <div className="rounded-lg border border-dashed border-border/60 py-8 flex flex-col items-center gap-3">
      <div className="text-muted-foreground/40">{icon}</div>
      <div className="text-center">
        <p className="text-sm text-muted-foreground">{title}</p>
        <p className="text-xs text-muted-foreground/60 mt-0.5">{description}</p>
      </div>
      {children}
    </div>
  )
}

function LoadingRow() {
  return (
    <div className="flex items-center gap-2 text-muted-foreground text-sm py-2">
      <Loader2 className="h-3.5 w-3.5 animate-spin" />
      <span>Loading…</span>
    </div>
  )
}

function IntegrationTable({ children }: { children: ReactNode }) {
  const [query, setQuery] = useState("")
  // Filter the fetched connections locally.
  return <div className="space-y-4 integration-table-area" data-search={query.trim().toLowerCase()}>
    <Input aria-label="Search integrations" placeholder="Search by name, provider, or status…" value={query} onChange={e => setQuery(e.target.value)} className="h-10 max-w-md" />
    <IntegrationSearchContext.Provider value={query.trim().toLowerCase()}>
      <div className="console-data-table overflow-x-auto"><table className="min-w-[760px]" aria-label="Integrations"><thead><tr><th>Name</th><th>Provider</th><th>Status</th><th>Details</th><th aria-label="Actions">Actions</th></tr></thead><tbody>{children}<tr className="integration-no-results"><td colSpan={5} className="text-center text-muted-foreground">No matching integrations. Try another search.</td></tr></tbody></table></div>
      {query && <p className="text-xs text-muted-foreground">Showing matches for “{query}”. <Button variant="link" size="sm" onClick={() => setQuery("")}>Clear search</Button></p>}
    </IntegrationSearchContext.Provider>
  </div>
}

const IntegrationSearchContext = createContext("")
function IntegrationRow({name, provider, status, details, actions}: {name: string; provider: string; status: string; details: ReactNode; actions: ReactNode}) {
  const query = useContext(IntegrationSearchContext)
  if (query && !`${name} ${PROVIDER_LABELS[provider] || provider} ${status} ${typeof details === "string" ? details : ""}`.toLowerCase().includes(query)) return null
  return <tr><td><div className="flex items-center gap-3"><ProviderIcon provider={provider}/><span className="font-medium">{name}</span></div></td><td className="text-muted-foreground">{PROVIDER_LABELS[provider] || provider}</td><td><Badge variant="secondary" className={status === "Action required" ? "text-amber-400" : ""}>{status}</Badge></td><td className="text-muted-foreground">{details}</td><td><div className="flex items-center justify-end gap-2">{actions}</div></td></tr>
}

function DisconnectButton({name, onDelete, pending}: {name: string; onDelete: () => Promise<unknown>; pending: boolean}) {
  const [open, setOpen] = useState(false)
  const [error, setError] = useState("")
  return <><Button variant="ghost" size="sm" aria-label={`Disconnect ${name}`} onClick={() => { setError(""); setOpen(true) }} className="text-muted-foreground hover:text-destructive"><Trash2 className="size-3.5" />Disconnect</Button>
    <Dialog open={open} onOpenChange={value => { if (!pending) setOpen(value) }}><DialogContent><DialogHeader><DialogTitle>Disconnect {name}?</DialogTitle><DialogDescription>This removes the connection from your workspace. Resources using it may need another integration for future operations.</DialogDescription></DialogHeader>
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <div className="flex justify-end gap-2"><Button variant="outline" disabled={pending} onClick={() => setOpen(false)}>Cancel</Button><Button variant="destructive" disabled={pending} onClick={async () => { try { await onDelete(); setOpen(false) } catch (e) { setError(e instanceof Error ? e.message : "Could not disconnect. Try again.") } }}>{pending && <Loader2 className="size-3 animate-spin" />}Disconnect</Button></div>
    </DialogContent></Dialog></>
}
