import { useState } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { useNavigate } from "@tanstack/react-router"
import { Loader2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import { models as modelsApi } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"
import { useOrgStore } from "@/store/org-store"
import { ModelFields } from "./model-fields"
import { modelBody, newModelDraft } from "@/components/models/model-draft"

/** The Model tab of New resource. onSaved lets go of its unsaved-changes guard. */
export function ModelForm({ projectId, onSaved }: { projectId: string; onSaved: () => void }) {
  const token = useAuthStore((s) => s.token)!
  const orgId = useOrgStore((s) => s.currentOrg?.id)!
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [draft, setDraft] = useState(newModelDraft())
  const body = modelBody(draft)
  const create = useMutation({
    mutationFn: () => modelsApi.create(orgId, projectId, body!, token),
    onSuccess: (m) => {
      onSaved()
      qc.invalidateQueries({ queryKey: ["models", orgId, projectId] })
      navigate({ to: "/projects/$id/models/$modelId", params: { id: projectId, modelId: m.id } })
    },
  })
  return (
    <div className="space-y-8">
      <ModelFields draft={draft} onChange={setDraft} orgId={orgId} projectId={projectId} token={token} />
      {create.isError && <p role="alert" className="text-xs text-destructive">{(create.error as Error).message}</p>}
      <Button disabled={!body || create.isPending} onClick={() => create.mutate()}>
        {create.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
        Add model
      </Button>
    </div>
  )
}
