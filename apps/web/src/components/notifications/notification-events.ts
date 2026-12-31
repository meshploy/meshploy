import { useQuery } from "@tanstack/react-query"
import { notifications as notificationsApi, type ApiNotificationEvent } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

export type Preset = "failures" | "failures-recoveries" | "everything" | "nothing"

const RECOVERIES = ["service.recovered", "node.online"]

export function presetEvents(preset: Preset, all: ApiNotificationEvent[]): string[] {
  switch (preset) {
    case "failures":
      return all.filter((e) => e.recommended).map((e) => e.event)
    case "failures-recoveries":
      return all.filter((e) => e.recommended || RECOVERIES.includes(e.event)).map((e) => e.event)
    case "everything":
      return all.map((e) => e.event)
    case "nothing":
      return []
  }
}

/** The default a new channel starts with, once the catalogue has loaded. */
export function defaultEvents(all: ApiNotificationEvent[]): string[] {
  return presetEvents("failures", all)
}

export function useNotificationEvents() {
  const token = useAuthStore((s) => s.token)!
  return useQuery({
    queryKey: ["notification-events"],
    queryFn: () => notificationsApi.events(token),
    staleTime: 60 * 60 * 1000, // a catalogue changes with a release, not a session
  })
}
