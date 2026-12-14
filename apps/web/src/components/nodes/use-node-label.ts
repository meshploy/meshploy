import { useQuery } from "@tanstack/react-query"
import { nodeLabel, nodes as nodesApi } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

/**
 * What to call a node the cluster names by its hostname: the name given to it
 * in the console, if any. A name no node has is shown as it is.
 */
export function useNodeLabel(): (k8sName: string) => string {
  const token = useAuthStore((s) => s.token)
  const orgId = useOrgStore((s) => s.currentOrg?.id)
  const { data = [] } = useQuery({
    queryKey: ["nodes", orgId],
    queryFn: () => nodesApi.list(orgId!, token!),
    enabled: !!orgId && !!token,
  })
  return (k8sName) => {
    const node = data.find((n) => n.k8s_node_name === k8sName || n.name === k8sName)
    return node ? nodeLabel(node) : k8sName
  }
}
