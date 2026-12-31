import { useQuery } from "@tanstack/react-query"
import { services as servicesApi, type ApiService } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

export type Notes = Awaited<ReturnType<typeof servicesApi.deployCheck>>["notes"]

/** Whether a machine has the memory the service's next deploy asks for. */
export function useMemoryNotes(service: ApiService | undefined, orgId: string | undefined, projectId: string): Notes {
  const token = useAuthStore((s) => s.token)!
  const { data } = useQuery({
    // What it asks for is part of the key: raising a limit asks again.
    queryKey: ["deploy-check", orgId, projectId, service?.id, service?.memory_request, service?.memory_limit, service?.node_id, service?.status],
    queryFn: () => servicesApi.deployCheck(orgId!, projectId, service!.id, token),
    enabled: !!orgId && service?.type === "application",
    refetchInterval: 60_000,
    retry: false,
  })
  return data?.notes ?? []
}
