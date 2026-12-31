import { useQuery } from "@tanstack/react-query"
import { modelTokens as tokensApi } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

export function useModelTokens(orgId: string | undefined, projectId: string) {
  const token = useAuthStore((s) => s.token)!
  return useQuery({
    queryKey: ["model-tokens", orgId, projectId],
    queryFn: () => tokensApi.list(orgId!, projectId, token),
    enabled: !!orgId,
    retry: false,
  })
}
