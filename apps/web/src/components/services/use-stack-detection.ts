import { useEffect, useState } from "react"
import { keepPreviousData, useQuery } from "@tanstack/react-query"
import { gitIntegrations } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

/**
 * Looks at the chosen repository and branch before the first build, and asks
 * the form to fill in what fits the app: the builder, the port, a start
 * command, the memory. Waits for typing to settle, since a public repository
 * is typed in by hand.
 */
export function useStackDetection(orgId: string | undefined, source: { gitIntegrationId: string; gitRepo: string; gitBranch: string; dockerfilePath: string; rootDir: string }) {
  const token = useAuthStore((s) => s.token)!
  const key = [source.gitIntegrationId, source.gitRepo.trim(), source.gitBranch.trim(), source.rootDir] as const
  const [settled, setSettled] = useState(key)
  useEffect(() => {
    const t = setTimeout(() => setSettled(key), 600)
    return () => clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key[0], key[1], key[2], key[3]])
  const [integration, repo, branch, folder] = settled
  return useQuery({
    queryKey: ["detect-stack", orgId, integration, repo, branch, folder],
    queryFn: () =>
      gitIntegrations.detect(orgId!, { git_integration_id: integration || undefined, repo, branch, root_dir: folder || undefined }, token),
    enabled: !!orgId && !!repo && !!branch,
    staleTime: 5 * 60_000,
    retry: false,
    // Choosing a folder looks again; the folder list stays while it does.
    placeholderData: keepPreviousData,
  })
}
