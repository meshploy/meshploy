import { createFileRoute, useParams } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { ResourceIntro } from "@/components/layout/resource-workbench"
import { ConfigSaveBar } from "@/components/layout/config-save-bar"
import { ResourcePermissionsSection } from "@/components/permissions/resource-permissions"
import { permissions, projects } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

export const Route = createFileRoute("/_app/projects/$id/access")({
  component: ProjectAccessTab,
})

/**
 * Who may do what on the whole project, its levels included, and on its
 * production alone; a level's own tab for a level.
 */
function ProjectAccessTab() {
  const { id } = useParams({ from: "/_app/projects/$id/access" })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const { data: project } = useQuery({
    queryKey: ["project", orgId, id],
    queryFn: () => projects.get(orgId, id, token),
    enabled: !!orgId,
  })
  const { data: list = [] } = useQuery({ queryKey: ["projects", orgId], queryFn: () => projects.list(orgId, token), enabled: !!orgId })
  const isRoot = !!project && !project.parent_project_id
  const { data: production = [] } = useQuery({
    queryKey: ["resource-permissions", orgId, "production", id],
    queryFn: () => permissions.listForResource(orgId, "production", id, token),
    enabled: !!orgId && isRoot,
  })
  // Without levels, production is the whole project; granted alone earlier, it still shows.
  const apart = isRoot && (production.length > 0 || !!list.find((p) => p.id === id)?.levels?.length)
  return (
    <ConfigSaveBar key={id}><div className="console-page space-y-6">
      <ResourceIntro title="Access" description="What members may do with this project in the console, and with everything in it" />
      {project && (
        <section aria-label={isRoot ? "All environments" : "This level"} className="space-y-2">
          {apart && <h2 className="text-sm font-medium">All environments</h2>}
          <ResourcePermissionsSection orgId={orgId} projectId={project.parent_project_id ?? ""} resourceType="project"
            resourceId={id} resourceName={isRoot ? project.name : `${project.env_name} of ${project.name}`} token={token} />
        </section>
      )}
      {project && apart && (
        <section aria-label="Production only" className="space-y-2">
          <h2 className="text-sm font-medium">Production only</h2>
          <ResourcePermissionsSection orgId={orgId} projectId={id} resourceType="production"
            resourceId={id} resourceName={`production of ${project.name}`} token={token} />
        </section>
      )}
    </div></ConfigSaveBar>
  )
}
