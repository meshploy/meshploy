import { type ApiModel, type ApiModelRevision, type ModelBody } from "@/lib/api"

export interface UrlFile { path: string; url: string; sha256: string }
export const emptyFile: UrlFile = { path: "", url: "", sha256: "" }

export interface ModelDraft {
  name: string
  /** The name the last repository suggested, replaced by the next one's unless it was edited. */
  suggested: string
  source: "huggingface" | "url"
  repo: string
  revision: string
  /** The saved token to read the repository with, "" for none. */
  credential: string
  found: ApiModelRevision | null
  chosen: string[]
  files: UrlFile[]
  storageGb: string
}

export function newModelDraft(m?: ApiModel): ModelDraft {
  const hf = m?.source === "huggingface"
  return {
    name: m?.name ?? "",
    suggested: "",
    source: m?.source ?? "huggingface",
    repo: m?.repo ?? "",
    revision: "",
    credential: m?.credential_id ?? "",
    found: null,
    chosen: hf ? m!.files.map((f) => f.path) : [],
    files: m && !hf ? m.files.map((f) => ({ path: f.path, url: f.url ?? "", sha256: f.checked_against === "given" ? f.sha256 : "" })) : [emptyFile],
    storageGb: m && !hf ? String(m.storage_gb) : "",
  }
}

/** What the API is asked for, or null while the form is not complete. */
export function modelBody(d: ModelDraft): ModelBody | null {
  const name = d.name.trim()
  if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(name)) return null
  if (d.source === "huggingface") {
    if (!d.found || (d.found.gated && !d.credential)) return null
    const files = d.found.files.filter((f) => d.chosen.includes(f.path)).map((f) => ({ path: f.path }))
    // The commit that was looked at, not the branch: the files are the ones shown.
    return files.length ? { name, source: "huggingface", repo: d.found.repo, revision: d.found.revision, files, ...(d.credential ? { credential_id: d.credential } : {}) } : null
  }
  const files = d.files.filter((f) => f.path.trim() || f.url.trim())
  if (!files.length || files.some((f) => !f.path.trim() || !/^https:\/\/\S+$/.test(f.url.trim()))) return null
  return {
    name, source: "url",
    files: files.map((f) => ({ path: f.path.trim(), url: f.url.trim(), ...(f.sha256.trim() ? { sha256: f.sha256.trim() } : {}) })),
    ...(Number(d.storageGb) > 0 ? { storage_gb: Math.ceil(Number(d.storageGb)) } : {}),
  }
}

/** Files of Python's pickle format, by name, as the API decides it. */
export function canRunCode(path: string) {
  const name = path.split("/").pop()!.toLowerCase()
  return /\.(pt|pth|ckpt|pkl|pickle|joblib|dill)$/.test(name) || /^(diffusion_)?(pytorch|adapter|training|optimizer|scheduler).*\.bin$/.test(name)
}
