import { useState } from "react"
import { useMutation, useQuery } from "@tanstack/react-query"
import QRCode from "qrcode"
import { nodes as nodesApi, orgs as orgsApi } from "@/lib/api"

/**
 * Letting a person add one phone. What they are sent holds no secret: the link
 * opens the steps, and signing in on the phone is what adds it. A hook, so the
 * panel's own button sends it, as it generates a token for other machines.
 */
export function usePhoneAllowance(orgId: string | undefined, token: string, enabled: boolean) {
  const [userId, setUserId] = useState("")
  const members = useQuery({ queryKey: ["members", orgId], queryFn: () => orgsApi.listMembers(orgId!, token), enabled: enabled && !!orgId })
  // Kept while it is renewed, so the code stays on screen, and shown only for
  // the person it was sent for.
  const [answer, setAnswer] = useState<{ userId: string; until: Date; qr: string } | null>(null)
  const link = `${window.location.origin}/join-phone`
  const allow = useMutation({
    mutationFn: async (userId: string) => {
      const { expires_at } = await nodesApi.allowPhone(orgId!, userId, token)
      setAnswer({ userId, until: new Date(expires_at), qr: await QRCode.toDataURL(link, { width: 180, margin: 1 }) })
    },
  })
  return {
    userId, members, allow, link,
    pick: (v: string) => { setUserId(v); allow.reset() },
    sent: answer?.userId === userId ? answer : null,
    send: () => allow.mutate(userId),
  }
}
