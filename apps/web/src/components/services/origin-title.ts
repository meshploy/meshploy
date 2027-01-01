import type { DeploymentOrigin } from "@/components/services/deployment-origin"

/** A build of an uploaded folder, which the builder reports as "Uploaded from <name>". */
export function fromFolder(o: DeploymentOrigin): boolean {
  return o.source === "build" && !o.source_branch && !!o.source_commit_message?.startsWith("Uploaded from ")
}

/** The headline: built from a branch, or moved here from another level. */
export function originTitle(o: DeploymentOrigin): string {
  switch (o.source) {
    case "build": return o.source_branch ? `Built from ${o.source_branch}` : fromFolder(o) ? "Built from a folder" : "Built here"
    case "promotion": return `Promoted from ${o.from_level || "the level below"}`
    case "bring_down": return `Brought down from ${o.from_level || "the level above"}`
    case "rollback": return "Rolled back"
    case "image": return "Deployed from an image"
    case "redeploy": return o.source_branch ? `Redeployed, built from ${o.source_branch}` : "Redeployed"
    case "password": return "Restarted with a new password"
    default: return ""
  }
}
