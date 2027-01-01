import { parse as parseYaml, parseDocument, isMap } from "yaml"
import { recommendedDbVersion } from "@/lib/db-versions"
import type { VisualService } from "@/components/stacks/stack-editor"

/** Service keys the visual editor renders. Anything else is reported as unmodelled. */
const MODELLED_KEYS = new Set(["image", "environment", "volumes", "x-meshploy"])

/** Reads compose `environment` in either form: a map, or a list of "K=V". */
function readEnv(raw: unknown): { key: string; value: string }[] {
  if (Array.isArray(raw)) {
    return raw.map((e) => {
      const str = String(e)
      const i = str.indexOf("=")
      return i < 0 ? { key: str, value: "" } : { key: str.slice(0, i), value: str.slice(i + 1) }
    })
  }
  if (raw && typeof raw === "object") {
    return Object.entries(raw as Record<string, unknown>).map(([key, value]) => ({
      key,
      value: value == null ? "" : String(value),
    }))
  }
  return []
}

export function newService(): VisualService {
  return {
    _key: crypto.randomUUID(),
    _origName: "",
    serviceType: "app",
    name: "",
    source: "git",
    image: "",
    integrationId: "",
    gitRepo: "",
    gitBranch: "main",
    builder: "railpack",
    builderNodeName: "",
    // Settings left empty are written out by the server on save, as Meshploy's
    // defaults, so the console keeps no copy of them to drift.
    builderCPURequest: "",
    builderMemoryRequest: "",
    env: [],
    volumes: [],
    unmodelled: [],
    port: 3000,
    replicas: 1,
    nodeId: "",
    cpuRequest: "",
    cpuLimit: "",
    memoryRequest: "",
    memoryLimit: "",
    dbEngine: "postgres",
    dbVersion: recommendedDbVersion("postgres"),
    dbStorageGB: 10,
  }
}

// Returns true if any service in the spec is missing an x-meshploy block.
export function specNeedsConversion(spec: string): boolean {
  try {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const doc = parseYaml(spec) as any
    const svcs = doc?.services
    if (!svcs || typeof svcs !== "object") return false
    return Object.values(svcs).some((s) => !(s as Record<string, unknown>)?.["x-meshploy"])
  } catch {
    return false
  }
}

/**
 * yamlToVisual reads each service's settings as written and invents none. The
 * Visual tab opens on the spec with Meshploy's defaults written out, so an
 * empty field is one apply derives, such as a port compose does not declare.
 */
export function yamlToVisual(spec: string): VisualService[] {
  try {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const doc = parseYaml(spec) as any
    const svcs = doc?.services
    if (!svcs || typeof svcs !== "object") return []

    return Object.entries(svcs).map(([name, raw]) => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      const svc = raw as any
      const mp = svc?.["x-meshploy"] ?? {}
      const isDb = mp?.type === "database"

      if (isDb) {
        const db = mp?.database ?? {}
        const engine = db.engine ?? "postgres"
        return {
          ...newService(),
          _key: crypto.randomUUID(),
          _origName: name,
          serviceType: "database" as const,
          name,
          env: readEnv(svc?.environment),
          volumes: Array.isArray(svc?.volumes) ? svc.volumes.map(String) : [],
          unmodelled: Object.keys(svc ?? {}).filter((k) => !MODELLED_KEYS.has(k)),
          dbEngine: engine,
          dbVersion: db.version != null ? String(db.version) : "",
          dbStorageGB: db.storage_gb ?? "",
          port: mp?.deploy?.port ?? "",
          replicas: mp?.deploy?.replicas ?? "",
          nodeId: mp?.deploy?.node ?? "",
        }
      }

      const src = mp?.source ?? {}
      const build = mp?.build ?? {}
      const deploy = mp?.deploy ?? {}
      const image: string = svc?.image ?? ""
      const integrationId: string = src.integration_id ?? ""
      const gitRepo: string = src.git ?? ""
      const source: "image" | "git" = integrationId || gitRepo ? "git" : image ? "image" : "git"

      return {
        ...newService(),
        _key: crypto.randomUUID(),
        _origName: name,
        serviceType: "app" as const,
        name,
        env: readEnv(svc?.environment),
        volumes: Array.isArray(svc?.volumes) ? svc.volumes.map(String) : [],
        unmodelled: Object.keys(svc ?? {}).filter((k) => !MODELLED_KEYS.has(k)),
        source,
        image,
        integrationId,
        gitRepo,
        gitBranch: src.branch ?? "",
        // Nixpacks was retired for Railpack, which apply builds a file naming it with.
        builder: build.builder === "nixpacks" ? "railpack" : build.builder ?? "",
        builderNodeName: build.builder_node ?? "",
        builderCPURequest: build.builder_cpu_request ?? "",
        builderMemoryRequest: build.builder_memory_request ?? "",
        port: deploy.port ?? "",
        replicas: deploy.replicas ?? "",
        nodeId: deploy.node ?? "",
        // Absent means absent. Defaulting these on read materialises resource
        // limits the spec never had as soon as the user opens the visual tab.
        cpuRequest: deploy.cpu_request ?? "",
        cpuLimit: deploy.cpu_limit ?? "",
        memoryRequest: deploy.memory_request ?? "",
        memoryLimit: deploy.memory_limit ?? "",
      }
    })
  } catch {
    return []
  }
}

/**
 * writeEnv updates a service's `environment`, but only when it actually
 * differs from what is already in the document.
 *
 * Replacing an unchanged block would rewrite it as a plain map and drop the
 * comments inside it - which is how a template's explanation of WHY a variable
 * is set disappears just because someone opened the visual tab. Leaving an
 * untouched block alone keeps both the comments and the author's chosen form
 * (map or "K=V" list).
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
function writeEnv(doc: any, name: string, env: { key: string; value: string }[]) {
  const rows = env.filter((e) => e.key.trim() !== "")
  const current = readEnv(doc.getIn(["services", name, "environment"])?.toJSON?.() ?? doc.getIn(["services", name, "environment"]))
  const same =
    current.length === rows.length &&
    current.every((c, i) => c.key === rows[i].key && c.value === rows[i].value)
  if (same) return
  if (rows.length === 0) {
    doc.deleteIn(["services", name, "environment"])
    return
  }
  const obj: Record<string, string> = {}
  for (const r of rows) obj[r.key.trim()] = r.value
  doc.setIn(["services", name, "environment"], doc.createNode(obj))
}

/** writeVolumes mirrors writeEnv for the service's mount list. */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
function writeVolumes(doc: any, name: string, volumes: string[]) {
  const rows = volumes.map((v) => v.trim()).filter(Boolean)
  const raw = doc.getIn(["services", name, "volumes"])
  const current: string[] = Array.isArray(raw?.toJSON?.() ?? raw) ? (raw.toJSON?.() ?? raw).map(String) : []
  if (current.length === rows.length && current.every((c, i) => c === rows[i])) return
  if (rows.length === 0) {
    doc.deleteIn(["services", name, "volumes"])
    return
  }
  doc.setIn(["services", name, "volumes"], doc.createNode(rows))
}

/**
 * visualToYaml applies the visual editor's changes back onto the ORIGINAL
 * document, rather than rebuilding one from the visual model.
 *
 * The model only describes what the visual editor can edit: image, source,
 * build and deploy. A compose file holds much more - environment, volumes,
 * depends_on, healthcheck, command, labels, the top-level volumes and networks
 * blocks, and comments - which regenerating from the model would delete.
 *
 * Editing the parsed document preserves untouched keys and comments, and only
 * the fields the visual editor owns are written. A service the user did not
 * change is skipped altogether, so it stays exactly as written.
 */
export function visualToYaml(
  services: VisualService[],
  originalSpec = "",
  unchanged: (s: VisualService) => boolean = () => false,
): string {
  const doc = (() => {
    try {
      const d = parseDocument(originalSpec)
      return d.errors.length === 0 ? d : parseDocument("")
    } catch {
      return parseDocument("")
    }
  })()

  if (!isMap(doc.get("services"))) doc.set("services", doc.createNode({}))
  const svcMap = doc.get("services") as ReturnType<typeof doc.createNode> & {
    items: { key: { value: string } }[]
  }

  // Drop services the visual editor removed. Compared on the original key, so a
  // rename is a rename rather than a delete plus an add that loses everything.
  const keep = new Set(services.map((s) => s._origName).filter(Boolean))
  for (const item of [...(svcMap.items ?? [])]) {
    const key = String(item.key?.value ?? "")
    if (key && !keep.has(key)) doc.deleteIn(["services", key])
  }

  const setIn = (path: (string | number)[], v: unknown) => {
    if (v === "" || v === undefined || v === null) doc.deleteIn(path)
    else doc.setIn(path, v)
  }

  for (const s of services) {
    if (unchanged(s)) continue
    const name = s.name.trim() || s._origName || "service"

    // Rename in place, carrying the whole node across so unmodelled keys move
    // with it.
    if (s._origName && s._origName !== name) {
      const node = doc.getIn(["services", s._origName])
      doc.deleteIn(["services", s._origName])
      doc.setIn(["services", name], node ?? doc.createNode({}))
    }
    if (!isMap(doc.getIn(["services", name]))) {
      doc.setIn(["services", name], doc.createNode({}))
    }

    if (s.serviceType === "database") {
      const engine = s.dbEngine || "postgres"
      // The image follows the engine and version; with no version, apply picks one.
      if (s.dbVersion) setIn(["services", name, "image"], `${engine}:${s.dbVersion}`)
      setIn(["services", name, "x-meshploy", "type"], "database")
      setIn(["services", name, "x-meshploy", "database", "engine"], engine)
      setIn(["services", name, "x-meshploy", "database", "version"], s.dbVersion)
      setIn(["services", name, "x-meshploy", "database", "storage_gb"], s.dbStorageGB)
      setIn(["services", name, "x-meshploy", "deploy", "port"], s.port)
      setIn(["services", name, "x-meshploy", "deploy", "replicas"], s.replicas)
      setIn(["services", name, "x-meshploy", "deploy", "node"], s.nodeId)
      continue
    }

    if (s.source === "image") {
      setIn(["services", name, "image"], s.image)
      // An image service has no git source or build step; clear any left from a
      // previous git configuration rather than leaving a contradictory spec.
      doc.deleteIn(["services", name, "x-meshploy", "source"])
      doc.deleteIn(["services", name, "x-meshploy", "build"])
    } else {
      doc.deleteIn(["services", name, "image"])
      setIn(["services", name, "x-meshploy", "source", "integration_id"], s.integrationId)
      setIn(["services", name, "x-meshploy", "source", "git"], s.gitRepo)
      setIn(["services", name, "x-meshploy", "source", "branch"], s.gitBranch)
      setIn(["services", name, "x-meshploy", "build", "builder"], s.builder)
      setIn(["services", name, "x-meshploy", "build", "builder_node"], s.builderNodeName)
      setIn(["services", name, "x-meshploy", "build", "builder_cpu_request"], s.builderCPURequest)
      setIn(["services", name, "x-meshploy", "build", "builder_memory_request"], s.builderMemoryRequest)
    }

    setIn(["services", name, "x-meshploy", "deploy", "port"], s.port)
    setIn(["services", name, "x-meshploy", "deploy", "replicas"], s.replicas)
    setIn(["services", name, "x-meshploy", "deploy", "node"], s.nodeId)
    // Written only when set. Empty clears the key instead of pinning a default,
    // so a spec that never declared limits does not acquire them by being looked at.
    setIn(["services", name, "x-meshploy", "deploy", "cpu_request"], s.cpuRequest)
    setIn(["services", name, "x-meshploy", "deploy", "cpu_limit"], s.cpuLimit)
    setIn(["services", name, "x-meshploy", "deploy", "memory_request"], s.memoryRequest)
    setIn(["services", name, "x-meshploy", "deploy", "memory_limit"], s.memoryLimit)

    writeEnv(doc, name, s.env)
    writeVolumes(doc, name, s.volumes)
  }

  return doc.toString({ lineWidth: 120 })
}
