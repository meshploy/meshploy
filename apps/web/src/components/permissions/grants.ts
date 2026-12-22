import { type ApiPermission, viaText, type ResourceAction } from "@/lib/api"

// How a person's grants are read for the access table (components/agents/agent-access.tsx).

export function buildOverrideMap(perms: ApiPermission[]): Map<string, ApiPermission[]> {
  const map = new Map<string, ApiPermission[]>()
  for (const p of perms) {
    if (p.resource_type === "project" || !p.parent_project_id) continue
    const list = map.get(p.parent_project_id) ?? []
    list.push(p)
    map.set(p.parent_project_id, list)
  }
  return map
}

export function groupByResource(perms: ApiPermission[]): {
  resourceId: string
  resourceName: string
  resourceType: string
  actions: ResourceAction[]
  via?: string
}[] {
  // One line per resource and source: a direct grant and one from another
  // source are changed in different places.
  const map = new Map<string, { resourceId: string; resourceName: string; resourceType: string; actions: ResourceAction[]; via?: string }>()
  for (const p of perms) {
    const via = p.via ? viaText(p.via) : undefined
    const key = `${p.resource_id}|${via ?? ""}`
    const existing = map.get(key)
    if (existing) {
      if (!existing.actions.includes(p.action)) existing.actions.push(p.action)
    } else {
      map.set(key, {
        resourceId: p.resource_id,
        resourceName: p.resource_name ?? p.resource_id.slice(0, 8),
        resourceType: p.resource_type,
        actions: [p.action],
        via,
      })
    }
  }
  return Array.from(map.values())
}

/** Project actions granted from another source, by where each comes from. */
export function buildProjectViaMap(perms: ApiPermission[]): Map<string, Map<ResourceAction, string>> {
  const map = new Map<string, Map<ResourceAction, string>>()
  for (const p of perms) {
    if (p.resource_type !== "project" || !p.via) continue
    if (!map.has(p.resource_id)) map.set(p.resource_id, new Map())
    map.get(p.resource_id)!.set(p.action, viaText(p.via))
  }
  return map
}

export function buildProjectGrantMap(perms: ApiPermission[]): Map<string, Set<ResourceAction>> {
  const map = new Map<string, Set<ResourceAction>>()
  for (const p of perms) {
    if (p.resource_type !== "project") continue
    if (!map.has(p.resource_id)) map.set(p.resource_id, new Set())
    map.get(p.resource_id)!.add(p.action)
  }
  return map
}
