import { SettingsWorkspace } from "@/components/layout/settings-workspace"
import { createFileRoute, Link } from "@tanstack/react-router"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { AlertCircle, Check, HardDrive, Loader2, Monitor, Moon, Pencil, Plus, Sun, X } from "lucide-react"
import { useState } from "react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select"
import {
  orgs as orgsApi,
  storage as storageApi,
  backups as backupsApi,
  entitlements as entitlementsApi,
  editionOf,
  featureLabel,
  ApiError,
  type ApiStorageIntegration,
  type ApiSystemBackupConfig,
  type ApiOrg,
} from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useIsAdmin, useOrgStore } from "@/store/org-store"
import { Section, inputCls } from "@/components/services/form-primitives"
import { UpgradeDialog } from "@/components/licence/upgrade-dialog"
import { ServerSection } from "@/components/system/server-section"
import { K3sSection } from "@/components/system/k3s-section"
import { CloudLinkSection } from "@/components/system/cloud-link-section"
import {
  RegistryLoginHint,
  UpgradeDialog as ServerUpgradeDialog,
} from "@/components/system/upgrade-dialog"
import { system as systemApi } from "@/lib/api/system"
import { metrics as metricsApi } from "@/lib/api/metrics"
import { DEFAULT_ENTERPRISE_IMAGE } from "@/lib/api/entitlements"
import { BackupCard } from "@/components/backups/backup-card"
import { RestoreAccordion } from "@/components/backups/restore-accordion"
import { cn } from "@/lib/utils"
import { ACCENT_GROUPS } from "@/lib/accents"
import { useAccentStore } from "@/store/accent-store"
import { useThemeStore, type ThemePreference } from "@/store/theme-store"
import { SegmentedControl } from "@/components/ui/segmented-control"
import { useBrand } from "@/lib/brand"
import { EeSettingsSection } from "@/ee"
import { TermInfo } from "@/help/term"

export const Route = createFileRoute("/_app/settings/")({
  component: SettingsPage,
})

function SettingsPage() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const setCurrentOrg = useOrgStore((s) => s.setCurrentOrg)

  const { data: org, isLoading } = useQuery({
    queryKey: ["org", orgId],
    queryFn: () => orgsApi.get(orgId, token),
    enabled: !!orgId,
  })

  // The Cloud link is the server owner's alone; nobody else gets its entry.
  const { data: upgrade } = useQuery({ queryKey: ["system-upgrade"], queryFn: () => systemApi.upgradeStatus(token) })
  const serverOwner = upgrade?.owner === true

  if (isLoading || !org) {
    return (
      <div className="console-page p-6 flex items-center gap-2 text-muted-foreground text-sm">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        <span>Loading…</span>
      </div>
    )
  }

  return (
    <div className="console-page settings-page p-6 space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">Settings</h1>
        <p className="text-sm text-muted-foreground mt-0.5">Manage your organization settings</p>
      </div>

      <SettingsWorkspace sections={[
        ["general", "General"], ["isolation", "Isolation"], ["appearance", "Appearance"],
        ...(EeSettingsSection ? [[EeSettingsSection.id, EeSettingsSection.label] as [string, string]] : []),
        ["monitoring", "Monitoring"], ["backups", "Backups"], ["server", "Server"], ["k3s", "Kubernetes"], ...(serverOwner ? [["cloud", "Meshploy Cloud"] as [string, string]] : []), ["licence", "Licence"],
      ]}>
      <div id="general"><GeneralSection org={org} onNameUpdated={(updated) => setCurrentOrg({ id: updated.id, name: updated.name, slug: updated.slug })} /></div>

      <div id="isolation"><IsolationSection org={org} /></div>

      <div id="appearance"><AppearanceSection /></div>

      {EeSettingsSection && <div id={EeSettingsSection.id}><EeSettingsSection.component orgId={orgId} /></div>}

      <div id="monitoring"><MonitoringSection orgId={orgId} /></div>

      <div id="backups"><SystemBackupSection /></div>

      {/* An anchor for the sidebar's version line. */}
      <div id="server" className="scroll-mt-6">
        <ServerSection />
      </div>

      <div id="k3s"><K3sSection /></div>

      {serverOwner && <div id="cloud"><CloudLinkSection /></div>}

      <div id="licence"><LicenseSection /></div>
      </SettingsWorkspace>
    </div>
  )
}

// LicenseSection is present in the open-source build on purpose: it is how an
// operator moves from CE to EE. The licence is activated first, on the
// Community image, and the switch to the Enterprise image follows. A licence
// stored on a Community binary unlocks nothing, because no Enterprise feature
// is compiled into it, so taking it early gives nothing away.
function LicenseSection() {
  const token = useAuthStore((s) => s.token)!
  const qc = useQueryClient()
  const [licenseToken, setLicenseToken] = useState("")
  const [error, setError] = useState<string | null>(null)
  const [comparing, setComparing] = useState(false)
  const [switching, setSwitching] = useState(false)
  const [replacing, setReplacing] = useState(false)

  const { data: ent, isLoading } = useQuery({
    queryKey: ["entitlements"],
    queryFn: () => entitlementsApi.get(token),
  })
  // Whether this user can switch the server from here: its owner, with the
  // updater on. Everyone else is shown the command instead.
  const { data: upgrade } = useQuery({
    queryKey: ["system-upgrade"],
    queryFn: () => systemApi.upgradeStatus(token),
  })
  const { data: version } = useQuery({
    queryKey: ["system-version"],
    queryFn: () => systemApi.versionInfo(token),
    staleTime: 60_000,
  })

  const { mutate: activate, isPending } = useMutation({
    mutationFn: () => entitlementsApi.activate(licenseToken.trim(), token),
    onSuccess: (updated) => {
      qc.setQueryData(["entitlements"], updated)
      setLicenseToken("")
      setError(null)
      setReplacing(false)
    },
    // The API's messages are already written for an operator ("this license has
    // expired", "not valid for this install's domain"), so show them verbatim
    // rather than flattening them into one generic failure.
    onError: (e) => setError(e instanceof ApiError ? e.detail : "Could not activate this licence."),
  })

  if (isLoading) {
    return (
      <Section title="Licence">
        <div className="flex items-center gap-2 text-sm text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          <span>Loading…</span>
        </div>
      </Section>
    )
  }

  const active = ent?.licensed && !ent.expired
  const community = ent ? editionOf(ent) === "community" : true
  const showForm = !active || replacing

  return (
    <Section
      title="Licence"
      subtitle={
        active
          ? community
            ? "Licensed, but running the Community image"
            : "Enterprise features are on for this server"
          : community
            ? "Community Edition"
            : "Enterprise image, no licence active"
      }
      // Only offered when there is something to upgrade to. On a licensed
      // install this would be pure noise.
      action={
        !active ? (
          <Button size="sm" variant="outline" className="h-7 text-xs" onClick={() => setComparing(true)}>
            Compare editions
          </Button>
        ) : undefined
      }
    >
      <UpgradeDialog open={comparing} onOpenChange={setComparing} />
      {active && ent && (
        <div className="rounded-md border border-border/60 bg-muted/20 px-4 py-3.5 space-y-3">
          <div className="flex items-center gap-2">
            <Check className="h-4 w-4 text-primary shrink-0" />
            <span className="text-sm font-medium">{featureLabel(ent.tier ?? "enterprise")} licence</span>
          </div>
          <dl className="grid grid-cols-[7rem_1fr] gap-x-4 gap-y-2 text-xs">
            {ent.customer && (
              <>
                <dt className="text-muted-foreground">Licensed to</dt>
                <dd>{ent.customer}</dd>
              </>
            )}
            {ent.expires_at && (
              <>
                <dt className="text-muted-foreground">Expires</dt>
                <dd>{expiryText(ent.expires_at)}</dd>
              </>
            )}
            <dt className="text-muted-foreground">Nodes</dt>
            <dd className={cn(ent.over_limit && "text-destructive")}>
              {ent.node_limit
                ? `${ent.node_count} of ${ent.node_limit}`
                : `Unlimited, ${ent.node_count} in use`}
            </dd>
            {ent.features.length > 0 && (
              <>
                <dt className="text-muted-foreground pt-0.5">Features</dt>
                <dd className="flex flex-wrap gap-1.5">
                  {ent.features.map((f) => (
                    <span key={f} className="text-[11px] px-2 py-0.5 rounded-md border border-border/60 bg-muted/40">
                      {featureLabel(f)}
                    </span>
                  ))}
                </dd>
              </>
            )}
          </dl>
        </div>
      )}

      {/* A licence that is installed but not in force - expired, wrong domain,
          over its node limit. Silence here would look like a broken install. */}
      {ent?.problem && (
        <div className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-3">
          <AlertCircle className="h-3.5 w-3.5 text-destructive shrink-0 mt-0.5" />
          <p className="text-xs text-destructive">{ent.problem}</p>
        </div>
      )}

      {/* Licensed, but the binary answering has no Enterprise feature compiled
          in. Without this the card above reads as a working Enterprise
          install. Hidden while there is a problem: a licence naming an image
          this server will not pull would only send the switch into a failure. */}
      {active && ent && community && !ent.problem && (
        <div className="rounded-md border border-border/60 bg-muted/20 p-3 space-y-3">
          <p className="text-xs text-muted-foreground">
            The licence is active, but this server runs the Community images, which
            have no Enterprise features built in. They take effect after switching
            to the Enterprise images:{" "}
            <span className="font-mono text-foreground">{ent.registry_scope || DEFAULT_ENTERPRISE_IMAGE}</span>{" "}
            with its console and proxy. Your data and settings stay.
          </p>
          {/* The last switch to Enterprise failed, most often for want of
              registry access, which only the gateway's root can grant. */}
          {upgrade?.edition === "enterprise" && upgrade.state === "failed" && (
            <div className="rounded-md border border-destructive/30 bg-destructive/5 p-3 space-y-1.5">
              <p className="text-xs text-destructive">The last switch to Enterprise failed.</p>
              <RegistryLoginHint />
            </div>
          )}
          {upgrade?.can_upgrade && version ? (
            <div className="flex justify-end">
              <Button size="sm" onClick={() => setSwitching(true)}>
                Switch to Enterprise
              </Button>
            </div>
          ) : (
            <div>
              <p className="text-xs text-muted-foreground mb-1">
                {upgrade?.enabled
                  ? "The server's owner can switch it from here. Or run on the gateway, then reload this page:"
                  : "Run on the gateway, then reload this page:"}
              </p>
              <code className="block rounded bg-muted/50 px-2 py-1.5 font-mono text-[11px] text-foreground overflow-x-auto">
                sudo meshploy server-upgrade --ee
              </code>
            </div>
          )}
          {version && (
            <ServerUpgradeDialog
              open={switching}
              onOpenChange={setSwitching}
              version={version}
              toEnterprise={{ image: ent.registry_scope || DEFAULT_ENTERPRISE_IMAGE }}
            />
          )}
        </div>
      )}

      {/* A build that trusts no signing key cannot verify a licence at all: a
          Community image older than licence verification, or one built without
          the key. Explaining that up front beats letting someone paste a
          licence they just paid for and receive a bare "this build trusts no
          license signing key". */}
      {ent && !ent.can_activate ? (
        <div className="rounded-md border border-border/60 bg-muted/20 p-3 space-y-3">
          <p className="text-xs text-muted-foreground">
            This build cannot verify a licence. Current images can, so update the
            server first, then paste the licence here.
          </p>
          <div>
            <p className="text-xs text-muted-foreground mb-1">
              Run on the gateway, then reload this page:
            </p>
            <code className="block rounded bg-muted/50 px-2 py-1.5 font-mono text-[11px] text-foreground overflow-x-auto">
              sudo meshploy server-upgrade
            </code>
          </div>
        </div>
      ) : !showForm ? (
        <div className="flex justify-end">
          <Button size="sm" variant="outline" className="h-7 text-xs" onClick={() => setReplacing(true)}>
            Replace licence
          </Button>
        </div>
      ) : (
        <div className="flex flex-col gap-1">
          <label className="text-xs text-muted-foreground">
            {active ? "New licence" : "Activate a licence"}
          </label>
          <textarea
            value={licenseToken}
            onChange={(e) => { setLicenseToken(e.target.value); setError(null) }}
            placeholder="mlic-v1.…"
            rows={3}
            spellCheck={false}
            className={cn(inputCls, "h-auto py-2 font-mono text-xs resize-y")}
          />
          {error && (
            <p className="text-xs text-destructive mt-1">{error}</p>
          )}
          <div className="flex justify-end gap-2 mt-2">
            {active && (
              <Button
                size="sm"
                variant="ghost"
                onClick={() => { setReplacing(false); setLicenseToken(""); setError(null) }}
              >
                Cancel
              </Button>
            )}
            <Button
              size="sm"
              onClick={() => activate()}
              disabled={isPending || licenseToken.trim() === ""}
            >
              {isPending && <Loader2 className="h-3.5 w-3.5 animate-spin mr-1.5" />}
              {active ? "Replace" : "Activate"}
            </Button>
          </div>
        </div>
      )}
    </Section>
  )
}

// expiryText is a licence's end date, with how far off it is.
function expiryText(iso: string): string {
  const at = new Date(iso)
  const date = at.toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" })
  const days = Math.ceil((at.getTime() - Date.now()) / 86_400_000)
  if (days <= 0) return date
  return `${date}, in ${days} ${days === 1 ? "day" : "days"}`
}

function ThemePicker() {
  const { theme, setTheme } = useThemeStore()
  return (
    <div>
      <p className="text-[11px] font-medium text-muted-foreground/50 uppercase tracking-wider mb-2">Theme</p>
      <SegmentedControl<ThemePreference>
        value={theme}
        onValueChange={setTheme}
        options={[
          { value: "system", label: "System", icon: <Monitor className="h-3.5 w-3.5" /> },
          { value: "light", label: "Light", icon: <Sun className="h-3.5 w-3.5" /> },
          { value: "dark", label: "Dark", icon: <Moon className="h-3.5 w-3.5" /> },
        ]}
      />
      <p className="mt-2 text-xs text-muted-foreground">Saved in this browser. System follows your device.</p>
    </div>
  )
}

function AppearanceSection() {
  const { accentId, setAccent } = useAccentStore()
  const brand = useBrand()

  // An organisation's own colour is everyone's in it, so there is nothing to pick.
  if (brand.accent) return (
    <Section title="Appearance" subtitle="Theme and accent color">
      <div className="space-y-5">
        <ThemePicker />
        <p className="flex items-center gap-2 text-sm text-muted-foreground">
          <span className="h-3 w-3 rounded-full shrink-0 ring-1 ring-black/20" style={{ background: brand.accent }} />
          {brand.name} sets the accent color for everyone in this organisation.
        </p>
      </div>
    </Section>
  )

  return (
    <Section title="Appearance" subtitle="Theme and accent color">
      <div className="space-y-4">
        <ThemePicker />
        {ACCENT_GROUPS.map((group) => (
          <div key={group.label}>
            <p className="text-[11px] font-medium text-muted-foreground/50 uppercase tracking-wider mb-2">
              {group.label}
            </p>
            <div className="flex flex-wrap gap-2">
              {group.colors.map((color) => {
                const isSelected = color.id === accentId
                return (
                  <Button
                    key={color.id}
                    variant="ghost"
                    onClick={() => setAccent(color.id)}
                    title={color.label}
                    className={cn(
                      "flex items-center gap-1.5 h-7 px-2.5 rounded-md text-xs transition-colors border",
                      isSelected
                        ? "bg-muted/60 text-foreground border-border"
                        : "text-muted-foreground hover:text-foreground hover:bg-muted/30 border-transparent"
                    )}
                  >
                    <span
                      className="h-3 w-3 rounded-full shrink-0 ring-1 ring-black/20"
                      style={{ background: color.value }}
                    />
                    {color.label}
                    {isSelected && <Check className="h-3 w-3 ml-0.5 shrink-0" />}
                  </Button>
                )
              })}
            </div>
          </div>
        ))}
      </div>
    </Section>
  )
}

function GeneralSection({ org, onNameUpdated }: { org: { id: string; name: string; slug: string }; onNameUpdated: (o: { id: string; name: string; slug: string }) => void }) {
  const token = useAuthStore((s) => s.token)!
  const qc = useQueryClient()
  const [editing, setEditing] = useState(false)
  const [nameVal, setNameVal] = useState(org.name)

  const { mutate: saveName, isPending } = useMutation({
    mutationFn: () => orgsApi.update(org.id, nameVal, token),
    onSuccess: (updated) => {
      qc.setQueryData(["org", org.id], updated)
      onNameUpdated(updated)
      setEditing(false)
    },
  })

  return (
    <Section title="Workspace">
      <div className="flex flex-col gap-1">
        <label className="text-xs text-muted-foreground">Name</label>
        {editing ? (
          <div className="flex items-center gap-2">
            <Input
              value={nameVal}
              onChange={(e) => setNameVal(e.target.value)}
              className="h-9 text-sm"
              onKeyDown={(e) => { if (e.key === "Enter") saveName(); if (e.key === "Escape") { setEditing(false); setNameVal(org.name) } }}
              autoFocus
            />
            <Button size="icon" variant="ghost" className="h-9 w-9 shrink-0" onClick={() => saveName()} disabled={isPending}>
              {isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5 text-primary" />}
            </Button>
            <Button size="icon" variant="ghost" className="h-9 w-9 shrink-0" onClick={() => { setEditing(false); setNameVal(org.name) }}>
              <X className="h-3.5 w-3.5" />
            </Button>
          </div>
        ) : (
          <div className="flex items-center gap-2">
            <div className="flex items-center h-9 px-3 rounded-md border border-border/60 bg-muted/20 flex-1 min-w-0">
              <span className="text-sm">{org.name}</span>
            </div>
            <Button size="icon" variant="ghost" className="h-9 w-9 shrink-0" onClick={() => setEditing(true)}>
              <Pencil className="h-3.5 w-3.5" />
            </Button>
          </div>
        )}
      </div>
    </Section>
  )
}

// How the organization's projects are kept apart from each other: one row
// per kind of isolation.
// How long node and service metrics are kept. Lowering it frees the space
// within the hour, when the stored readings are next cleaned up.
function MonitoringSection({ orgId }: { orgId: string }) {
  const token = useAuthStore((s) => s.token)!
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const { data } = useQuery({ queryKey: ["metric-settings", orgId], queryFn: () => metricsApi.settings(orgId, token) })
  const set = useMutation({
    mutationFn: (days: number) => metricsApi.setRetention(orgId, days, token),
    onSuccess: (updated) => {
      qc.setQueryData(["metric-settings", orgId], updated)
      qc.invalidateQueries({ queryKey: ["node"] })
      qc.invalidateQueries({ queryKey: ["service"] })
    },
  })
  return (
    <Section title="Monitoring" subtitle="Metrics history for nodes and services">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <span className="text-sm font-medium">Keep metrics for</span>
          <p className="max-w-md text-xs leading-relaxed text-muted-foreground">
            Every node and service is read once a minute. After a day each five minutes of readings is kept as one,
            with its highest CPU and memory, until this many days have passed.
          </p>
          {!isAdmin && <p className="text-xs text-muted-foreground">Only an owner or admin can change this.</p>}
          {set.error && (
            <p className="flex items-center gap-1.5 text-xs text-destructive">
              <AlertCircle className="h-3.5 w-3.5 shrink-0" />
              {set.error instanceof ApiError ? set.error.message : "Could not change how long metrics are kept"}
            </p>
          )}
        </div>
        {data && (
          <div className="flex items-center gap-2">
            {set.isPending && <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />}
            {isAdmin ? (
              <SegmentedControl
                value={String(data.retention_days)}
                onValueChange={(v) => set.mutate(Number(v))}
                options={data.choices.map((d) => ({ value: String(d), label: d === 1 ? "1 day" : `${d} days` }))}
              />
            ) : (
              <span className="text-sm tabular-nums">{data.retention_days === 1 ? "1 day" : `${data.retention_days} days`}</span>
            )}
          </div>
        )}
      </div>
    </Section>
  )
}

function IsolationSection({ org }: { org: ApiOrg }) {
  const token = useAuthStore((s) => s.token)!
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const on = !!org.network_isolation

  const { mutate: setIsolation, isPending, error } = useMutation({
    mutationFn: (enabled: boolean) => orgsApi.setNetworkIsolation(org.id, enabled, token),
    onSuccess: (updated) => qc.setQueryData(["org", org.id], updated),
  })

  return (
    <Section title="Isolation" subtitle="How projects are kept apart from each other">
      <div className="flex items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex items-center gap-1.5">
            <span className="text-sm font-medium">Network</span>
            <TermInfo id="environments.network-isolation" />
          </div>
          <p className="text-xs text-muted-foreground leading-relaxed">
            Each project takes traffic only from its own services, its levels, projects that use its services' published
            variables, and the machines, so routes and published ports keep working. Outgoing traffic is unchanged.
            A project can be opened as an exception in its own settings.
          </p>
          {!isAdmin && <p className="text-xs text-muted-foreground">Only an owner or admin can change this.</p>}
          {error && (
            <p className="flex items-center gap-1.5 text-xs text-destructive">
              <AlertCircle className="h-3.5 w-3.5 shrink-0" />
              {error instanceof ApiError ? error.message : "Could not change network isolation"}
            </p>
          )}
        </div>
        <div className="shrink-0 pt-0.5">
          {isPending
            ? <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
            : <Switch checked={on} onCheckedChange={(v) => setIsolation(v)} disabled={!isAdmin} aria-label="Isolate projects from each other on the network" />}
        </div>
      </div>
      <SandboxRow orgId={org.id} />
    </Section>
  )
}

// Sandboxing is switched per project or level, in its own settings; here is
// where it stands across the organization, and how new projects start.
function SandboxRow({ orgId }: { orgId: string }) {
  const token = useAuthStore((s) => s.token)!
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const { data } = useQuery({
    queryKey: ["org-sandbox", orgId],
    queryFn: () => orgsApi.sandbox(orgId, token),
  })
  const { mutate: setNewProjects, isPending, error } = useMutation({
    mutationFn: (on: boolean) => orgsApi.setSandboxNewProjects(orgId, on, token),
    onSuccess: (updated) => qc.setQueryData(["org-sandbox", orgId], updated),
  })
  const noNode = !!data && data.nodes.length === 0

  return (
    <div className="mt-4 space-y-2 border-t border-border/60 pt-4">
      <div className="flex items-center gap-1.5">
        <span className="text-sm font-medium">Sandbox</span>
        <TermInfo id="environments.sandbox" />
      </div>
      <p className="text-xs text-muted-foreground leading-relaxed">
        A sandboxed project runs its apps and jobs on gVisor, a kernel of their own, so code that escapes its container
        lands there and not on the machine. Its databases stay on the host&apos;s kernel. An owner or admin switches it on in a
        project&apos;s or level&apos;s own settings, or when creating it.
      </p>
      {data && (
        <div className="flex items-start justify-between gap-4 rounded-md border border-border/60 px-3 py-2.5">
          <div className="space-y-0.5">
            <p className="text-xs font-medium">Start new projects sandboxed</p>
            <p className="text-xs text-muted-foreground leading-relaxed">
              {data.new_projects_required
                ? <>Required: {data.new_projects_why}</>
                : "Sets the switch on the New project form, and what a project created through the API or an assistant gets when it does not say. Projects that already exist keep their own."}
            </p>
            {error && (
              <p className="flex items-center gap-1.5 text-xs text-destructive">
                <AlertCircle className="h-3.5 w-3.5 shrink-0" />
                {error instanceof ApiError ? error.message : "Could not change it"}
              </p>
            )}
          </div>
          <div className="shrink-0 pt-0.5">
            {isPending
              ? <Loader2 className="h-4 w-4 animate-spin text-muted-foreground" />
              : <Switch
                  checked={data.new_projects}
                  onCheckedChange={(v) => setNewProjects(v)}
                  disabled={!isAdmin || data.new_projects_required || (noNode && !data.new_projects)}
                  aria-label="Start new projects sandboxed"
                />}
          </div>
        </div>
      )}
      {data && (
        <>
          <p className="text-xs text-muted-foreground">
            {data.nodes.length > 0
              ? <>Can run sandboxed projects: <span className="font-mono text-foreground">{data.nodes.join(", ")}</span></>
              : <>No node can run sandboxed projects yet. Run <code className="font-mono text-foreground">sudo meshploy install sandbox</code> on one.</>}
          </p>
          {data.projects.length > 0 ? (
            <ul className="flex flex-wrap gap-1.5">
              {data.projects.map((p) => (
                <li key={p.id}>
                  <Link
                    to="/projects/$id/settings"
                    params={{ id: p.id }}
                    hash="project-isolation"
                    className="inline-flex items-center gap-1 rounded-full border border-emerald-500/20 bg-emerald-500/10 px-2 py-0.5 text-[11px] text-emerald-400 hover:bg-emerald-500/20"
                  >
                    {p.name}{p.level && <span className="text-emerald-400/70">· {p.level}</span>}
                    {p.required && <span className="text-emerald-400/70">· required</span>}
                  </Link>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-xs text-muted-foreground">No project is sandboxed.</p>
          )}
        </>
      )}
    </div>
  )
}

function SystemBackupSection() {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const qc = useQueryClient()
  const [editing, setEditing] = useState(false)
  const [storageId, setStorageId]   = useState("")
  const [schedule,  setSchedule]    = useState("0 2 * * *")
  const [retention, setRetention]   = useState("30")
  const [prefix,    setPrefix]      = useState("")
  const [error,     setError]       = useState<string | null>(null)

  const { data: storageList = [] } = useQuery({
    queryKey: ["storage-integrations", orgId],
    queryFn: () => storageApi.list(orgId, token).then((r) => r ?? []),
    enabled: !!orgId,
  })

  const { data: cfg, isLoading } = useQuery({
    queryKey: ["system-backup", orgId],
    queryFn: () => backupsApi.getSystem(orgId, token),
    enabled: !!orgId,
  })

  const upsertMut = useMutation({
    mutationFn: () => backupsApi.upsertSystem(orgId, {
      storage_integration_id: storageId,
      schedule: schedule.trim(),
      retention_days: parseInt(retention) || 30,
      path_prefix: prefix.trim() || undefined,
      enabled: true,
    }, token),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["system-backup", orgId] })
      setEditing(false)
      setError(null)
    },
    onError: (err: Error) => setError(err.message),
  })

  const toggleMut = useMutation({
    mutationFn: (enabled: boolean) => backupsApi.upsertSystem(orgId, {
      storage_integration_id: cfg!.storage_integration_id,
      schedule: cfg!.schedule,
      retention_days: cfg!.retention_days,
      path_prefix: cfg!.path_prefix,
      enabled,
    }, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["system-backup", orgId] }),
  })

  const deleteMut = useMutation({
    mutationFn: () => backupsApi.deleteSystem(orgId, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["system-backup", orgId] }),
  })

  const triggerMut = useMutation({
    mutationFn: () => backupsApi.triggerSystem(orgId, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["system-backup", orgId] }),
  })

  const [accordionOpen, setAccordionOpen] = useState(false)
  const [restoringKey, setRestoringKey] = useState<string | null>(null)

  const { data: objects, isLoading: objectsLoading } = useQuery({
    queryKey: ["system-backup-objects", orgId],
    queryFn: () => backupsApi.listSystemObjects(orgId, token),
    enabled: accordionOpen && !!cfg,
  })

  const restoreMut = useMutation({
    mutationFn: (key: string) => backupsApi.restoreSystem(orgId, key, token),
    onMutate: (key) => setRestoringKey(key),
    onSettled: () => setRestoringKey(null),
  })

  function startEdit(existing?: ApiSystemBackupConfig) {
    setStorageId(existing?.storage_integration_id ?? storageList[0]?.id ?? "")
    setSchedule(existing?.schedule ?? "0 2 * * *")
    setRetention(String(existing?.retention_days ?? 30))
    setPrefix(existing?.path_prefix ?? "")
    setError(null)
    setEditing(true)
  }

  const selectedStorage = storageList.find((s: ApiStorageIntegration) => s.id === storageId)

  return (
    <Section
      title="System Backup"
      subtitle="Automated backup of Meshploy's own database to object storage"
    >
      {isLoading ? (
        <div className="flex items-center gap-2 text-muted-foreground text-sm">
          <Loader2 className="h-3.5 w-3.5 animate-spin" /><span>Loading…</span>
        </div>
      ) : storageList.length === 0 ? (
        <div className="flex items-center gap-3 text-sm text-muted-foreground">
          <HardDrive className="h-4 w-4 text-muted-foreground/40 shrink-0" />
          <span>No storage integrations configured. <Link to="/integrations/new" search={{ category: "storage" }} className="text-primary hover:underline">Add one</Link> to enable system backups.</span>
        </div>
      ) : editing ? (
        <div className="space-y-3">
          <div className="flex flex-col gap-1">
            <label className="text-xs text-muted-foreground/60">Storage</label>
            <Select value={storageId} onValueChange={(v) => v && setStorageId(v)}>
              <SelectTrigger className="w-full! h-9 text-sm bg-muted/20 border-border/60">
                <SelectValue>{selectedStorage?.name ?? "Select storage"}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {storageList.map((s: ApiStorageIntegration) => (
                  <SelectItem key={s.id} value={s.id}>{s.name}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="grid grid-cols-2 gap-3">
            <div className="flex flex-col gap-1">
              <label className="text-xs text-muted-foreground/60">Schedule (cron)</label>
              <input value={schedule} onChange={(e) => setSchedule(e.target.value)}
                placeholder="0 2 * * *"
                className={cn(inputCls, "font-mono")} />
            </div>
            <div className="flex flex-col gap-1">
              <label className="text-xs text-muted-foreground/60">Retention (days)</label>
              <input type="number" min={1} value={retention} onChange={(e) => setRetention(e.target.value)}
                className={inputCls} />
            </div>
          </div>
          <div className="flex flex-col gap-1">
            <label className="text-xs text-muted-foreground/60">Path prefix (optional)</label>
            <input value={prefix} onChange={(e) => setPrefix(e.target.value)}
              placeholder="e.g. meshploy/system"
              className={cn(inputCls, "font-mono")} />
          </div>
          {error && (
            <div className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              <AlertCircle className="h-3.5 w-3.5 shrink-0 mt-0.5" />{error}
            </div>
          )}
          <div className="flex items-center gap-2">
            <Button size="sm" onClick={() => upsertMut.mutate()} disabled={upsertMut.isPending || !storageId || !schedule.trim()}>
              {upsertMut.isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin mr-1.5" /> : null}
              {cfg ? "Save changes" : "Enable backup"}
            </Button>
            <Button size="sm" variant="ghost" onClick={() => { setEditing(false); setError(null) }}>Cancel</Button>
          </div>
        </div>
      ) : cfg ? (
        <BackupCard
          config={cfg}
          storageName={storageList.find((s: ApiStorageIntegration) => s.id === cfg.storage_integration_id)?.name ?? cfg.storage_integration_id}
          onTrigger={() => triggerMut.mutate()}
          isTriggerPending={triggerMut.isPending}
          onEdit={() => startEdit(cfg)}
          onToggle={(enabled) => toggleMut.mutate(enabled)}
          isTogglePending={toggleMut.isPending}
          onDelete={() => deleteMut.mutate()}
          isDeletePending={deleteMut.isPending}
          footer={
            <RestoreAccordion
              objects={objects}
              isLoading={objectsLoading}
              onRestore={(key) => restoreMut.mutate(key)}
              isRestorePending={restoreMut.isPending}
              restoringKey={restoringKey}
              onOpenChange={setAccordionOpen}
            />
          }
        />
      ) : (
        <div className="flex items-center gap-3">
          <p className="text-sm text-muted-foreground flex-1">No backup configured for the system database.</p>
          <Button size="sm" variant="outline" className="gap-1.5 shrink-0" onClick={() => startEdit()}>
            <Plus className="h-3.5 w-3.5" /> Configure
          </Button>
        </div>
      )}
    </Section>
  )
}

