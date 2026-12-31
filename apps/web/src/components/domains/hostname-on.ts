import { type ApiDomain, type ApiDomainRoute } from "@/lib/api/domains"

/** The hostname a subdomain has in a zone of a base domain - the same shape the
 *  API builds. */
export function hostnameOn(route: ApiDomainRoute, d: ApiDomain): string {
  if (route.zone === "internal") return `${route.subdomain}.${d.internal_subdomain}.${d.base_domain}`
  if (route.zone === "preview") return `${route.subdomain}.${d.preview_subdomain}.${d.base_domain}`
  return `${route.subdomain}.${d.base_domain}`
}
