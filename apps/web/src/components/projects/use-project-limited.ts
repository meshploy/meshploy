import { useQuery } from "@tanstack/react-query"
import { projects as projectsApi } from "@/lib/api"

/**
 * Whether you see this project limited to what you were granted inside it.
 * Then nothing is created in it from here: that needs the project itself.
 * Shares the project layout's query, so it costs no request of its own.
 */
export function useProjectLimited(orgId: string | undefined, projectId: string, token: string) {
  const { data } = useQuery({
    queryKey: ["project", orgId, projectId],
    queryFn: () => projectsApi.get(orgId!, projectId, token),
    enabled: !!orgId,
  })
  return !!data?.limited
}

/**
 * What you may do, as the server checks it: create in this level, or change
 * the project itself, its levels and settings. An older API that does not say
 * leaves everything offered, as before.
 */
export function projectMay(project: { can?: string[] | null; can_inside?: string[] | null } | undefined, action: "view" | "create" | "update" | "delete") {
  const can = (action === "create" ? project?.can_inside : undefined) ?? project?.can
  return !Array.isArray(can) || can.includes(action)
}

export function useProjectCan(orgId: string | undefined, projectId: string, token: string) {
  const { data } = useQuery({
    queryKey: ["project", orgId, projectId],
    queryFn: () => projectsApi.get(orgId!, projectId, token),
    enabled: !!orgId,
  })
  return (action: "create" | "update" | "delete") => projectMay(data, action)
}
