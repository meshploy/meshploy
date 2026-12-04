import { useQuery } from "@tanstack/react-query"
import { Check, Loader2 } from "lucide-react"
import { nodes as nodesApi } from "@/lib/api"
import { cn } from "@/lib/utils"

/**
 * The machines a pool's runners may run on. None chosen is every machine that
 * builds, since CI is build work; choosing picks from every machine in the
 * cluster, apps-only ones too. A machine that only joins the network is not in
 * the cluster, so it is not offered.
 */
export function MachinePicker({ orgId, token, value, onChange }: { orgId: string; token: string; value: string[]; onChange: (v: string[]) => void }) {
  const list = useQuery({ queryKey: ["nodes", orgId], queryFn: () => nodesApi.list(orgId, token) })
  const machines = (list.data ?? [])
    .filter(n => n.k3s_role && n.mesh_role !== "mesh")
    .map(n => ({ id: n.k8s_node_name || n.name, label: n.name, builds: n.mesh_role === "builder" || n.mesh_role === "workload_builder" }))
  const building = machines.filter(m => m.builds).map(m => m.label)
  const any = value.length === 0
  const toggle = (id: string) => onChange(value.includes(id) ? value.filter(v => v !== id) : [...value, id])

  if (list.isLoading) return <div className="flex items-center gap-2 text-sm text-muted-foreground"><Loader2 className="size-4 animate-spin" />Loading machines…</div>

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap gap-2" role="group" aria-label="Machines">
        <button type="button" aria-pressed={any} onClick={() => onChange([])}
          className={cn("inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-sm transition-colors",
            any ? "border-primary/60 bg-primary/10 text-foreground" : "border-border text-muted-foreground hover:bg-muted/40")}>
          {any && <Check className="size-3.5" />}Every machine that builds
        </button>
        {machines.map(m => {
          const on = value.includes(m.id)
          return (
            <button key={m.id} type="button" aria-pressed={on} onClick={() => toggle(m.id)}
              className={cn("inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-sm transition-colors",
                on ? "border-primary/60 bg-primary/10 text-foreground" : "border-border text-muted-foreground hover:bg-muted/40")}>
              {on && <Check className="size-3.5" />}{m.label}
              {m.builds && <span className="text-xs text-muted-foreground">builds</span>}
            </button>
          )
        })}
      </div>
      <p className="text-xs text-muted-foreground">
        {any
          ? (building.length ? `Runners go to ${building.join(", ")}, whichever has room.` : "No machine builds yet. Choose machines, or let one build in its settings.")
          : `Runners go only to ${value.length === 1 ? "this machine" : "these machines"}, whichever has room.`}
      </p>
    </div>
  )
}
