import { ResourcePanel } from "@/components/layout/resource-workbench"
import { createFileRoute, Link, useNavigate } from "@tanstack/react-router"
import { useEffect, useState } from "react"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import {
  ArrowLeft, Bot, Check, Copy, KeyRound, Loader2, Plus, Shield, Trash2, User,
} from "lucide-react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select"
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog"
import {
  agents as agentsApi,
  tokenState,
  type AgentDTO,
  type AgentRole,
  type AgentTokenDTO,
} from "@/lib/api"
import { AgentAccess } from "@/components/agents/agent-access"
import { ConfigSaveBar } from "@/components/layout/config-save-bar"
import { ExpiresSelect } from "@/components/forms/expires-select"
import { defaultExpiry } from "@/components/forms/default-expiry"
import { TokenRevealDialog } from "@/components/agents/token-reveal-dialog"
import {
  MCP_CLIENT_GUIDES,
  MCP_TOKEN_PLACEHOLDER,
  getMcpClientGuide,
  type McpClientId,
} from "@/components/agents/mcp-clients"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore, useOrgRole } from "@/store/org-store"
import { cn, formatRelativeTime } from "@/lib/utils"
import { AgentSessions } from "@/components/auth/connected-sessions"
import { mcpAddress } from "@/components/auth/mcp-address"
import { useEdgeChannel } from "@/components/system/use-edge-channel"
import { system } from "@/lib/api/system"

export const Route = createFileRoute("/_app/agents/$agentId")({
  component: AgentDetailPage,
})

function AgentDetailPage() {
  const { agentId } = Route.useParams()
  const role = useOrgRole()
  const navigate = useNavigate()
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!

  useEffect(() => {
    if (role === "member") navigate({ to: "/" })
  }, [role, navigate])

  const { data: agents = [], isLoading } = useQuery({
    queryKey: ["agents", orgId],
    queryFn: () => agentsApi.list(orgId, token),
    enabled: !!orgId,
  })

  const agent = agents.find((a) => a.id === agentId)

  const [showAddToken, setShowAddToken] = useState(false)
  const [revealToken, setRevealToken] = useState<string | null>(null)

  if (!agent && agents.length > 0) {
    return <div className="console-page p-6 text-sm text-muted-foreground">Agent not found.</div>
  }

  return (
    <ConfigSaveBar key={agentId}><div className="console-page space-y-6">
      <div className="space-y-4">
        <Link
          to="/connectors"
          className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground transition-colors"
        >
          <ArrowLeft className="h-3.5 w-3.5" />
          Connectors
        </Link>

        {agent && <AgentHeader agent={agent} />}
      </div>

      {isLoading || !agent ? (
        <div className="flex items-center gap-2 text-muted-foreground text-sm">
          <Loader2 className="h-3.5 w-3.5 animate-spin" />
          <span>Loading…</span>
        </div>
      ) : (
        <>
          <div className="resource-overview-columns"><div className="space-y-6 min-w-0">

          <TokensSection
            agent={agent}
            orgId={orgId}
            token={token}
            onAddToken={() => setShowAddToken(true)}
          />

          <AgentAccess orgId={orgId} agent={agent} token={token} />

          </div><aside className="space-y-6 min-w-0">
          <McpConnectPanel />
          <ResourcePanel title="Agent access"><p className="text-sm text-muted-foreground leading-relaxed">Connect tools using one of this agent's keys, or connect a client that signs in (Claude) as this agent from its approval page. Resource permissions determine which parts of the workspace this agent can access.</p></ResourcePanel>
          <ResourcePanel title="Connected assistants" description="Clients an owner or admin connected to act as this agent."><AgentSessions orgId={orgId} agentId={agent.id} token={token} /></ResourcePanel>
          </aside></div>
          <DangerZone agent={agent} orgId={orgId} token={token} />

          <AddTokenDialog
            open={showAddToken}
            onOpenChange={setShowAddToken}
            orgId={orgId}
            agentId={agent.id}
            token={token}
            onCreated={(plaintext) => { setShowAddToken(false); setRevealToken(plaintext) }}
          />

          <TokenRevealDialog
            open={!!revealToken}
            onOpenChange={(o) => { if (!o) setRevealToken(null) }}
            token={revealToken}
            agentName={agent.name}
            mcpUrl={mcpAddress()}
          />
        </>
      )}
    </div></ConfigSaveBar>
  )
}

// ---------------------------------------------------------------------------
// Header
// ---------------------------------------------------------------------------

function AgentHeader({ agent }: { agent: AgentDTO }) {
  return (
    <div className="flex items-center gap-3">
      <div className="flex items-center justify-center w-10 h-10 rounded-full bg-primary/10 shrink-0">
        <Bot className="h-5 w-5 text-primary" />
      </div>
      <div className="flex-1 min-w-0">
        <div className="flex items-center gap-2">
          <h1 className="truncate">{agent.name}</h1>
          <RoleBadge role={agent.role} />
        </div>
        <p className="text-sm text-muted-foreground">
          Created {formatRelativeTime(new Date(agent.created_at))}
        </p>
      </div>
    </div>
  )
}

function RoleBadge({ role }: { role: AgentRole }) {
  if (role === "admin") return (
    <Badge className="gap-1 text-[11px] px-1.5 py-0 h-5 bg-primary/10 text-primary border-primary/20 hover:bg-primary/10">
      <Shield className="h-2.5 w-2.5" />admin
    </Badge>
  )
  return (
    <Badge variant="secondary" className="gap-1 text-[11px] px-1.5 py-0 h-5">
      <User className="h-2.5 w-2.5" />member
    </Badge>
  )
}

// ---------------------------------------------------------------------------
// MCP connect
// ---------------------------------------------------------------------------

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <Button
      size="icon"
      variant="ghost"
      className="h-8 w-8 shrink-0"
      aria-label={label}
      onClick={async () => {
        await navigator.clipboard.writeText(value)
        setCopied(true)
        setTimeout(() => setCopied(false), 2000)
      }}
    >
      {copied ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
    </Button>
  )
}

function McpConnectPanel() {
  const [clientId, setClientId] = useState<McpClientId>("claude-code")
  const guide = getMcpClientGuide(clientId)
  const edge = useEdgeChannel()
  const { data: info } = useQuery({ queryKey: ["login-info"], queryFn: system.loginInfo })
  // The console serves the API too, until the server has said its own address.
  const address = guide.server ? (info?.api_url ?? window.location.origin) : mcpAddress()
  const snippet = guide.snippet?.(address, MCP_TOKEN_PLACEHOLDER, edge) ?? ""

  return (
    <div className="rounded-lg border border-border/60 overflow-hidden">
      <div className="px-4 py-3 border-b border-border/40 bg-muted/20">
        <p className="text-xs font-medium text-muted-foreground uppercase tracking-wider">Connect</p>
      </div>
      <div className="p-4 space-y-4">
        <div className="space-y-1.5">
          <p className="text-xs text-muted-foreground font-medium">Address</p>
          <div className="flex items-center gap-2">
            <code className="flex-1 min-w-0 text-xs font-mono bg-muted/50 border border-border/40 rounded px-3 py-2 text-foreground overflow-hidden text-ellipsis whitespace-nowrap">
              {address}
            </code>
            <CopyButton value={address} label="Copy address" />
          </div>
        </div>

        <div className="space-y-1.5">
          <p className="text-xs text-muted-foreground font-medium">Configuration</p>
          <Select value={clientId} onValueChange={(v) => setClientId((v as McpClientId) ?? "claude-code")}>
            <SelectTrigger className="w-full! h-8 text-xs bg-muted/20 border-border/60">
              {/* Base UI renders the raw value unless the label is passed as children. */}
              <SelectValue placeholder="Choose your agent platform">{guide.name}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {MCP_CLIENT_GUIDES.map((g) => (
                <SelectItem key={g.id} value={g.id}>{g.name}</SelectItem>
              ))}
            </SelectContent>
          </Select>

          {guide.snippet ? (
            <div className="space-y-1.5 pt-1">
              <p className="text-[11px] text-muted-foreground/60">
                Paste this into <span className="font-mono text-muted-foreground">{guide.file}</span>
                {guide.hint ? <>. {guide.hint}</> : <>, swapping{" "}
                <span className="font-mono text-muted-foreground">{MCP_TOKEN_PLACEHOLDER}</span> for one of the
                agent&apos;s keys below.</>}
              </p>
              <div className="relative">
                <pre className="text-xs font-mono bg-muted/50 border border-border/40 rounded px-3 py-2 pr-11 text-foreground overflow-x-auto">
                  {snippet}
                </pre>
                <div className="absolute top-1.5 right-1.5">
                  <CopyButton value={snippet} label={`Copy ${guide.name} configuration`} />
                </div>
              </div>
            </div>
          ) : (
            <p className="pt-1 text-[11px] text-muted-foreground/60">{guide.note}</p>
          )}
        </div>
      </div>
    </div>
  )
}

// ---------------------------------------------------------------------------
// Tokens
// ---------------------------------------------------------------------------

function TokensSection({ agent, orgId, token, onAddToken }: {
  agent: AgentDTO
  orgId: string
  token: string
  onAddToken: () => void
}) {
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <h2 className="text-sm font-medium">Keys</h2>
        <Button size="sm" variant="outline" className="gap-1.5 h-7 text-xs" onClick={onAddToken}>
          <Plus className="h-3.5 w-3.5" />
          New key
        </Button>
      </div>

      {agent.tokens.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border/50 py-8 flex flex-col items-center gap-2 text-muted-foreground">
          <p className="text-xs">No keys. Make one to let this agent sign in.</p>
        </div>
      ) : (
        <div className="rounded-lg border border-border/60 overflow-hidden divide-y divide-border/40">
          {agent.tokens.map((t) => (
            <TokenRow key={t.id} tokenMeta={t} agentId={agent.id} orgId={orgId} token={token} />
          ))}
        </div>
      )}
    </div>
  )
}

function TokenRow({ tokenMeta, agentId, orgId, token }: {
  tokenMeta: AgentTokenDTO
  agentId: string
  orgId: string
  token: string
}) {
  const qc = useQueryClient()
  const state = tokenState(tokenMeta)

  const { mutate: revoke, isPending } = useMutation({
    mutationFn: () => agentsApi.revokeToken(orgId, agentId, tokenMeta.id, token),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["agents", orgId] }),
  })

  return (
    <div className="flex items-center gap-3 px-4 py-3">
      <div className="flex items-center justify-center w-8 h-8 rounded-full bg-muted/40 shrink-0">
        <KeyRound className="h-3.5 w-3.5 text-muted-foreground" />
      </div>
      <div className="flex-1 min-w-0">
        <div className="flex items-center gap-2">
          <p className="text-sm font-medium truncate">{tokenMeta.name || "token"}</p>
          <TokenStateBadge state={state} />
        </div>
        <p className="text-xs text-muted-foreground font-mono">
          {tokenMeta.token_prefix}…
          <span className="font-sans ml-2">
            {tokenMeta.last_used_at
              ? `used ${formatRelativeTime(new Date(tokenMeta.last_used_at))}`
              : "never used"}
          </span>
          {tokenMeta.expires_at && state !== "expired" && (
            <span className="font-sans ml-2">· expires {new Date(tokenMeta.expires_at).toLocaleDateString()}</span>
          )}
        </p>
      </div>

      {state === "active" && (
        <Button
          size="sm"
          variant="ghost"
          className="h-7 text-xs text-destructive hover:text-destructive shrink-0"
          onClick={() => revoke()}
          disabled={isPending}
        >
          {isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : "Revoke"}
        </Button>
      )}
    </div>
  )
}

function TokenStateBadge({ state }: { state: ReturnType<typeof tokenState> }) {
  if (state === "active") return (
    <Badge className="gap-1 text-[11px] px-1.5 py-0 h-5 bg-emerald-500/10 text-emerald-400 border-emerald-500/20 hover:bg-emerald-500/10">
      active
    </Badge>
  )
  if (state === "expired") return (
    <Badge variant="secondary" className="text-[11px] px-1.5 py-0 h-5 text-muted-foreground">expired</Badge>
  )
  return (
    <Badge className="text-[11px] px-1.5 py-0 h-5 bg-destructive/10 text-destructive border-destructive/20 hover:bg-destructive/10">
      revoked
    </Badge>
  )
}

// ---------------------------------------------------------------------------
// Add token dialog
// ---------------------------------------------------------------------------

function AddTokenDialog({ open, onOpenChange, orgId, agentId, token, onCreated }: {
  open: boolean
  onOpenChange: (open: boolean) => void
  orgId: string
  agentId: string
  token: string
  onCreated: (plaintext: string) => void
}) {
  const qc = useQueryClient()
  const [name, setName] = useState("")
  const [expiresAt, setExpiresAt] = useState<string | undefined | null>(defaultExpiry)

  // Each opening starts from an empty form.
  const [wasOpen, setWasOpen] = useState(open)
  if (open !== wasOpen) {
    setWasOpen(open)
    if (open) { setName(""); setExpiresAt(defaultExpiry()) }
  }

  const { mutate, isPending, error } = useMutation({
    mutationFn: () => agentsApi.createToken(orgId, agentId, {
      name: name.trim() || undefined,
      expires_at: expiresAt ?? undefined,
    }, token),
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ["agents", orgId] })
      onCreated(res.token)
    },
  })

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>New key</DialogTitle>
          <DialogDescription>Another key for this agent, for rotating the old one or for a second place that uses it. Shown once.</DialogDescription>
        </DialogHeader>

        <div className="space-y-3">
          <div className="flex flex-col gap-3">
            <label className="text-xs font-medium text-muted-foreground">Name <span className="text-muted-foreground/50">(optional)</span></label>
            <Input
              placeholder="ci-runner"
              value={name}
              onChange={(e) => setName(e.target.value)}
              className="h-9 text-sm"
              autoFocus
            />
          </div>
          <div className="flex flex-col gap-3">
            <label className="text-xs font-medium text-muted-foreground">Expires</label>
            <ExpiresSelect onChange={setExpiresAt} />
          </div>
          {error && <p className="text-xs text-destructive">{(error as Error).message}</p>}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => mutate()} disabled={isPending || expiresAt === null} className="gap-1.5">
            {isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
            Create key
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

// ---------------------------------------------------------------------------
// Danger zone
// ---------------------------------------------------------------------------

function DangerZone({ agent, orgId, token }: { agent: AgentDTO; orgId: string; token: string }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [confirm, setConfirm] = useState("")

  const { mutate, isPending, error, isError } = useMutation({
    mutationFn: () => agentsApi.remove(orgId, agent.id, token),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["agents", orgId] })
      navigate({ to: "/connectors" })
    },
  })

  return (
    <section className="space-y-4">
      <div>
        <h2 className="text-sm font-medium text-destructive/80">Danger zone</h2>
        <p className="text-xs text-muted-foreground mt-0.5">Irreversible actions. Proceed with caution.</p>
      </div>

      <div className="rounded-lg border border-destructive/30 bg-destructive/5 p-4 space-y-4">
        <div>
          <p className="text-sm font-medium">Delete agent</p>
          <p className="text-xs text-muted-foreground mt-0.5">
            Permanently deletes this agent, revokes all its keys and connected assistants, and removes its permission grants.
          </p>
        </div>
        <div className="space-y-2">
          <p className="text-xs text-muted-foreground">
            Type <code className="font-mono text-foreground">{agent.name}</code> to confirm:
          </p>
          <Input
            className={cn("h-9 text-sm max-w-xs")}
            placeholder={agent.name}
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
          />
        </div>
        <Button
          variant="destructive"
          size="sm"
          className="gap-1.5"
          disabled={confirm !== agent.name || isPending}
          onClick={() => mutate()}
        >
          {isPending ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
          Delete agent
        </Button>
        {isError && <p className="text-xs text-destructive">{(error as Error).message}</p>}
      </div>
    </section>
  )
}
