import { useQuery } from "@tanstack/react-query"
import { orgs } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

/** The features this workspace has turned on. Each reads as off until known. */
export function useFeatures() {
  const token = useAuthStore((s) => s.token)
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const { data, isPending } = useQuery({
    queryKey: ["org", orgId],
    queryFn: () => orgs.get(orgId!, token!),
    enabled: !!token && !!orgId,
  })
  return { loading: isPending, runners: !!data?.runners_enabled, previews: !!data?.previews_enabled }
}
