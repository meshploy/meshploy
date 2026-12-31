import { useState } from "react"

export function useResourceSearch() {
  const [search, setSearch] = useState("")
  const matches = (resource: {
    name?: string
    hostname?: string
    image?: string
    description?: string
  }) =>
    [resource.name, resource.hostname, resource.image, resource.description]
      .filter(Boolean)
      .join(" ")
      .toLowerCase()
      .includes(search.toLowerCase().trim())
  return { search, setSearch, matches }
}
