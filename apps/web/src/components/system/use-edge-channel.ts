import { useQuery } from "@tanstack/react-query"
import { system } from "@/lib/api/system"
import { useAuthStore } from "@/store/auth-store"

/** Whether this server is on the edge channel, whose CLI is then the one to install. */
export function useEdgeChannel() {
  const token = useAuthStore((s) => s.token)
  const { data: ver } = useQuery({ queryKey: ["system-version"], queryFn: () => system.versionInfo(token!), enabled: !!token, staleTime: 60 * 1000, retry: false })
  return ver?.channel === "edge"
}
