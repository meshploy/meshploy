import { type ApiDatabaseConfig, type RestoreCheck } from "@/lib/api"

export type Engine = ApiDatabaseConfig["engine"]

/** What a restored copy holds, in its engine's words. */
export function heldText(c: RestoreCheck, engine?: Engine) {
  if (c.rows == null) return null
  const n = (v: number) => v.toLocaleString("en")
  if (c.tables == null) return `${n(c.rows)} ${c.rows === 1 ? "key" : "keys"}`
  const [table, row] = engine === "mongodb" ? ["collection", "document"] : ["table", "row"]
  // SQL engines estimate their rows; a collection's documents are counted.
  const about = engine === "mongodb" ? "" : "about "
  return `${n(c.tables)} ${c.tables === 1 ? table : table + "s"}, ${about}${n(c.rows)} ${c.rows === 1 ? row : row + "s"}`
}
