import { createFileRoute, useParams } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { ResourceIntro } from "@/components/layout/resource-workbench"
import { ConfigSaveBar } from "@/components/layout/config-save-bar"
import { ResourcePermissionsSection } from "@/components/permissions/resource-permissions"
import { projects } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"

export const Route = createFileRoute("/_app/projects/$id/access")({
  component: ProjectAccessTab,
})

/** Who may do what on the whole project, its levels included; a level's own tab for a level. */
function ProjectAccessTab() {
  const { id } = useParams({ from: "/_app/projects/$id/access" })
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const { data: project } = useQuery({
    queryKey: ["project", orgId, id],
    queryFn: () => projects.get(orgId, id, token),
    enabled: !!orgId,
  })
  return (
    <ConfigSaveBar key={id}><div className="console-page space-y-6">
      <ResourceIntro title="Access" description="What members may do with this project in the console, and with everything in it" />
      {project && (
        <ResourcePermissionsSection orgId={orgId} projectId={project.parent_project_id ?? ""} resourceType="project"
          resourceId={id} resourceName={project.name} token={token} />
      )}
    </div></ConfigSaveBar>
  )
}
