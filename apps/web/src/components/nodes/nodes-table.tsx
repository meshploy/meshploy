import { Link, useNavigate } from "@tanstack/react-router"
import { Badge } from "@/components/ui/badge"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { NodeStatusDot } from "./node-status-dot"
import { formatRelativeTime } from "@/lib/utils"
import type { Node } from "@/types"

interface NodesTableProps {
  nodes: Node[]
}

export function NodesTable({ nodes }: NodesTableProps) {
  const navigate = useNavigate()

  return (
    <div className="console-data-table quiet-surface rounded-xl border border-border overflow-hidden">
      <Table>
        <TableHeader>
          <TableRow className="hover:bg-transparent border-border/60">
            <TableHead className="text-xs font-medium text-muted-foreground w-45">Name</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Mesh IP</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Role</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Cluster</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">Resources</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground">K3s</TableHead>
            <TableHead className="text-xs font-medium text-muted-foreground w-36">Last Seen</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {nodes.length === 0 && <TableRow><TableCell colSpan={7} className="py-10 text-center text-muted-foreground">No nodes to display. Adjust your filters or connect a node.</TableCell></TableRow>}
          {nodes.map((node) => (
            <TableRow
              key={node.id}
              tabIndex={0}
              aria-label={`Open node ${node.name}`}
              onKeyDown={e => { if (e.target === e.currentTarget && e.key === "Enter") navigate({ to: "/nodes/$id", params: { id: node.id } }) }}
              className="cursor-pointer hover:bg-muted/30 border-border/40 transition-colors"
              onClick={e => { if (!(e.target as HTMLElement).closest("a,button")) navigate({ to: "/nodes/$id", params: { id: node.id } }) }}
            >
              <TableCell className="py-3.5">
                <Link to="/nodes/$id" params={{ id: node.id }} className="font-medium hover:text-primary">{node.name}</Link>
                {node.needsReview && (
                  <Badge className="ml-2 text-[10px] px-1.5 py-0 h-4.5 bg-sky-500/10 text-sky-400 border-sky-500/20 border" title="Joined by itself; no admin has looked at it yet">
                    New
                  </Badge>
                )}
              </TableCell>
              <TableCell className="py-3.5">
                <code className="text-xs font-mono text-muted-foreground bg-muted/50 px-1.5 py-0.5 rounded">
                  {node.tailscaleIP}
                </code>
              </TableCell>
              <TableCell className="py-3.5">
                <Badge variant={node.k3sRole === "server" ? "default" : "secondary"} className="text-[10px] font-medium px-1.5 py-0 h-4.5">
                  {node.meshRole === "mesh" ? "mesh" : node.k3sRole}
                </Badge>
              </TableCell>
              <TableCell className="py-3.5">
                {node.k8sMember ? (
                  <Badge className="text-[10px] px-1.5 py-0 h-4.5 bg-emerald-500/10 text-emerald-400 border-emerald-500/20 border">
                    In Cluster
                  </Badge>
                ) : (
                  <Badge variant="outline" className="text-[10px] px-1.5 py-0 h-4.5 text-muted-foreground">
                    {node.meshRole === "mesh" ? "Mesh only" : "Not Joined"}
                  </Badge>
                )}
              </TableCell>
              <TableCell className="py-3.5">
                <span className="text-xs text-muted-foreground tabular-nums">
                  {node.cpuCores}c / {node.memoryGB.toFixed(1)} GB / {node.diskGB.toFixed(0)} GB
                </span>
              </TableCell>
              <TableCell className="py-3.5">
                <code className="text-xs font-mono text-muted-foreground/70">{node.k3sVersion}</code>
              </TableCell>
              <TableCell className="py-3.5">
                <div className="flex items-center gap-1.5">
                  <NodeStatusDot status={node.status} />
                  {node.removalRequestedAt ? (
                    <span className="text-xs text-amber-400/80">Removing</span>
                  ) : node.status === "online" ? (
                    <span className="text-xs text-emerald-400/80">Connected</span>
                  ) : (
                    <span className="text-xs text-muted-foreground/50">
                      {formatRelativeTime(node.lastSeenAt ?? node.headscaleLastSeen)}
                    </span>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}
