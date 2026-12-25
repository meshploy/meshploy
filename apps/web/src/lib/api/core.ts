import { askReauth, REAUTH_REQUIRED, ReauthCancelled } from "@/store/reauth-store"

declare global {
  interface Window {
    __MESHPLOY_CONFIG__?: { apiUrl: string }
  }
}

// In production: BASE is "" - all paths (/api/v1/...) are relative, Caddy routes /api/* to port 4000.
// In dev: BASE is "http://localhost:4000" so the full path becomes http://localhost:4000/api/v1/...
const BASE = import.meta.env.VITE_DEMO_MODE === "true" ? "" :
  window.__MESHPLOY_CONFIG__?.apiUrl ??
  import.meta.env.VITE_API_URL ??
  "http://localhost:4000"

// API_BASE is exported for building non-fetch URLs (e.g. <img src>) that need the
// same origin resolution as apiFetch. "" in production (relative), full URL in dev.
export const API_BASE = BASE

export class ApiError extends Error {
  constructor(
    public status: number,
    public detail: string,
    public title?: string
  ) {
    super(detail)
    this.name = "ApiError"
  }
}

export async function apiFetch<T>(
  path: string,
  options: RequestInit = {},
  token?: string | null
): Promise<T> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    ...(options.headers as Record<string, string>),
  }
  if (token) headers["Authorization"] = `Bearer ${token}`

  const res = await fetch(`${BASE}${path}`, { ...options, headers })

  if (!res.ok) {
    // Huma returns RFC 7807 problem details
    let detail = res.statusText
    let title: string | undefined
    try {
      const body = await res.json()
      detail = body.detail ?? body.message ?? detail
      title = body.title
    } catch {
      // A body that is not JSON leaves the status and default detail, which is
      // what the caller shows.
    }
    // An action that asks again: once the person confirmed it's them, it is tried again.
    if (res.status === 403 && title === REAUTH_REQUIRED) {
      if (await askReauth()) return apiFetch<T>(path, options, token)
      throw new ReauthCancelled()
    }
    throw new ApiError(res.status, detail, title)
  }

  // 204 No Content, or a success that says nothing else (a 201 for a created
  // thing whose caller reads it back) - both mean "done".
  if (res.status === 204) return undefined as T
  const text = await res.text()
  return (text ? JSON.parse(text) : undefined) as T
}
