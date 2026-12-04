import { createFileRoute } from "@tanstack/react-router"
import { RunnerAppsTab } from "@/components/integrations/sections"

export const Route = createFileRoute("/_app/integrations/_tabs/runners")({
  component: RunnerAppsTab,
})
