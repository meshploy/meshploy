import { type UpgradeStatus } from "@/lib/api/system"

/** An upgrade is queued or running on the server. */
export function upgradeInProgress(s: UpgradeStatus | undefined): boolean {
  return !!s && (s.pending || s.state === "running")
}
