import { useQuery } from "@tanstack/react-query"
import { projects as projectsApi } from "@/lib/api"
import type { ProjectAccess } from "@/components/agents/agent-access"

/** The workspace's projects, with none granted: what a new agent starts with. */
export function useFreshProjects(orgId: string, token: string): ProjectAccess[] {
  const { data = [] } = useQuery({ queryKey: ["projects", orgId], queryFn: () => projectsApi.list(orgId, token), enabled: !!orgId })
  return data.map((p) => ({ id: p.id, name: p.name, slug: p.slug, granted: new Set(), via: new Map(), inside: [], insideLevels: new Set() }))
}
