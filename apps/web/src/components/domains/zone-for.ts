/** The zone among zones that holds name, the longest that is name or a parent
 *  of it; undefined when none does. */
export function zoneFor(zones: string[] | null | undefined, name: string): string | undefined {
  let best: string | undefined
  for (const z of zones ?? []) {
    if ((name === z || name.endsWith("." + z)) && z.length > (best?.length ?? 0)) best = z
  }
  return best
}
