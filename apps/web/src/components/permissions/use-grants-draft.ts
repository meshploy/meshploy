import { useEffect } from "react"
import { useQueryClient, type QueryKey } from "@tanstack/react-query"
import { rebaseKeys, useConfigDraft, useConfigSave } from "@/components/layout/config-save-bar"
import { permissions as permissionsApi, type PermissionBody } from "@/lib/api"

/**
 * Grants as a sorted list of keys, kept as a draft until Save, as everywhere
 * else in the console. grantOf says whose grant a key is, and which.
 */
export function useGrantsDraft(name: string, saved: string[], { orgId, token, grantOf, refresh }: {
  orgId: string
  token: string
  grantOf: (key: string) => [userId: string, grant: PermissionBody]
  refresh: QueryKey[]
}) {
  const qc = useQueryClient()
  const draft = useConfigDraft(saved)
  const savedJSON = JSON.stringify(saved)
  const { sync } = draft
  useEffect(() => sync(JSON.parse(savedJSON), rebaseKeys), [sync, savedJSON])
  useConfigSave(name, draft, async () => {
    try {
      // Given first: an agent's asks to confirm, and giving up must leave nothing changed.
      for (const k of draft.value.filter((k) => !saved.includes(k))) await permissionsApi.grant(orgId, ...grantOf(k), token)
      for (const k of saved.filter((k) => !draft.value.includes(k))) await permissionsApi.revoke(orgId, ...grantOf(k), token)
    } finally {
      // A failure half way too: what was given before it is given.
      await Promise.all(refresh.map((queryKey) => qc.invalidateQueries({ queryKey })))
    }
  })
  return draft
}
