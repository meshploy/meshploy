import { useQuery } from "@tanstack/react-query"
import { deployments as deploymentsApi } from "@/lib/api"
import type { BoardCell, BoardGroup, EnvironmentLevel } from "@/lib/api/projects"

/**
 * The services a promotion from `from` to `to` would move an image that `to`
 * rolled back from: promoted there once, found wrong, and rolled back. Promote
 * offers what the level below runs, and until it has a fix that is the same
 * image, so it is said before it goes up again. Read from each target's
 * deployments: a rollback, and the image it replaced.
 */
export function useRolledBackFrom(orgId: string, token: string, group: BoardGroup, from: EnvironmentLevel, to: EnvironmentLevel) {
  const moves = planPromotion(group, from, to, true).moves
  const targets = moves
    .map((m) => ({ move: m, there: group.cells.find((c) => c.level_id === to.project_id && c.lineage_id === m.lineage_id) }))
    .filter((t): t is { move: BoardCell; there: BoardCell } => !!t.there)
  const { data = [] } = useQuery({
    // What the target runs is in the key: a rollback there asks again.
    queryKey: ["rolled-back-from", orgId, to.project_id, targets.map((t) => `${t.there.service_id}:${t.there.image}:${t.there.source}:${t.move.image}`).join()],
    enabled: targets.length > 0,
    queryFn: async () => {
      const found: { service_name: string; image: string; at: string }[] = []
      for (const t of targets) {
        const deps = (await deploymentsApi.list(orgId, to.project_id, t.there.service_id, token)).filter((d) => d.status === "success")
        // Newest first: a rollback, and the success before it is what it replaced.
        for (let i = 0; i < deps.length - 1; i++) {
          if (deps[i].source === "rollback" && deps[i + 1].image === t.move.image) {
            found.push({ service_name: t.move.service_name, image: t.move.image, at: deps[i].created_at })
            break
          }
        }
      }
      return found
    },
  })
  return data
}

export type Skip = "unchanged" | "older" | "never_built" | "not_here" | "from_below"

/**
 * What promoting a group from one level to the next would do, by the rule the
 * API applies: a service moves when its image here was built after what runs
 * above (or nothing runs above yet), and otherwise stays, for a reason.
 */
/** When a cell's image was built: what Promote compares, as the API does. */
const builtAt = (c: BoardCell) => new Date(c.image_built_at ?? c.deployed_at ?? 0)

/** A level above a group's entry running something made there, not promoted to it: a hotfix. */
export function builtHere(cell: BoardCell | undefined, group: BoardGroup | null) {
  if (!cell || !group || group.path[0] === cell.level_id || !group.path.includes(cell.level_id)) return false
  return cell.arrival === "build" || cell.arrival === "image"
}

export function planPromotion(group: BoardGroup, from: EnvironmentLevel, to: EnvironmentLevel, overwrite = false) {
  const lineages = [...new Set(group.cells.map((c) => c.lineage_id))]
  const moves: BoardCell[] = []
  const stays: { name: string; reason: Skip }[] = []
  for (const lineage of lineages) {
    const here = group.cells.find((c) => c.level_id === from.project_id && c.lineage_id === lineage)
    const up = group.cells.find((c) => c.level_id === to.project_id && c.lineage_id === lineage)
    const name = (here ?? up ?? group.cells.find((c) => c.lineage_id === lineage))!.service_name
    if (!here) stays.push({ name, reason: "not_here" })
    else if (!here.image) stays.push({ name, reason: "never_built" })
    else if (up?.image && up.image === here.image) stays.push({ name, reason: "unchanged" })
    else if (!overwrite && up?.image && builtAt(here) <= builtAt(up))
      stays.push({ name, reason: "older" })
    else moves.push(here)
  }
  return { moves, stays }
}
