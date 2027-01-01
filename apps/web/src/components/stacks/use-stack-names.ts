import { useQuery } from "@tanstack/react-query"
import { stacks as stacksApi } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

/**
 * useStackNames maps stack id → name for one project.
 *
 * Resources carry only `stack_id`, so the name is resolved here rather than
 * denormalised onto every resource DTO. The query key matches the stacks list
 * used elsewhere in the project, so the list is fetched once and shared.
 */
export function useStackNames(orgId: string | undefined, projectId: string | undefined) {
  const token = useAuthStore((s) => s.token)!
  const { data: stacks = [] } = useQuery({
    queryKey: ["stacks", orgId, projectId],
    queryFn: () => stacksApi.list(orgId!, projectId!, token),
    enabled: !!orgId && !!projectId,
  })
  return new Map(stacks.map((s) => [s.id, s.name]))
}
