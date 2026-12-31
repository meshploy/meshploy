import { useState } from "react"
import { useMutation, useQueryClient } from "@tanstack/react-query"
import { KeyRound, Loader2, Trash2 } from "lucide-react"
import { Field, inputCls } from "@/components/services/form-primitives"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { Switch } from "@/components/ui/switch"
import { modelTokens as tokensApi, type ApiModelToken } from "@/lib/api"
import { cn } from "@/lib/utils"
import { useAuthStore } from "@/store/auth-store"
import { useIsAdmin } from "@/store/org-store"
import { useModelTokens } from "@/components/models/use-model-tokens"

/** Saved Hugging Face tokens: add one, replace it, delete it. onAdded gives a new one's id. */
export function ModelTokensDialog({ orgId, projectId, label = "Tokens", className, onAdded }: { orgId: string; projectId: string; label?: string; className?: string; onAdded?: (id: string) => void }) {
  const token = useAuthStore((s) => s.token)!
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const { data, isError, error } = useModelTokens(orgId, projectId)
  const [open, setOpen] = useState(false)
  const [name, setName] = useState("")
  const [secret, setSecret] = useState("")
  const [everyProject, setEveryProject] = useState(false)
  const [replacing, setReplacing] = useState<ApiModelToken | null>(null)
  const refresh = () => qc.invalidateQueries({ queryKey: ["model-tokens", orgId] })
  const save = useMutation({
    mutationFn: () => replacing
      ? tokensApi.replace(orgId, projectId, replacing.id, secret.trim(), token)
      : tokensApi.add(orgId, projectId, { name: name.trim(), token: secret.trim(), every_project: everyProject }, token),
    onSuccess: (t) => {
      refresh()
      if (!replacing) onAdded?.(t.id)
      setName(""); setSecret(""); setEveryProject(false); setReplacing(null)
      if (onAdded) setOpen(false)
    },
  })
  const remove = useMutation({ mutationFn: (id: string) => tokensApi.delete(orgId, projectId, id, token), onSuccess: refresh })
  const startReplacing = (t: ApiModelToken | null) => { setReplacing(t); setSecret(""); save.reset(); remove.reset() }
  const list = data?.tokens ?? []

  return (
    <Dialog open={open} onOpenChange={(o) => { setOpen(o); if (!o) { startReplacing(null); setName("") } }}>
      <DialogTrigger render={<Button type="button" size="sm" variant="outline" className={cn("shrink-0 gap-1.5", className)} />}>
        <KeyRound className="h-3.5 w-3.5" /> {label}
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Hugging Face tokens</DialogTitle>
          <DialogDescription>For repositories that are private or ask you to accept their terms. Meshploy sends a token to Hugging Face only, and never shows it again.</DialogDescription>
        </DialogHeader>
        {isError && <p role="alert" className="text-xs text-destructive">{(error as Error).message}</p>}
        {list.length > 0 && (
          <ul className="divide-y divide-border/40 rounded-lg border border-border/60" aria-label="Saved tokens">
            {list.map((t) => (
              <li key={t.id} className="flex items-center gap-2 px-3 py-2">
                <div className="min-w-0 flex-1">
                  <p className="flex items-center gap-1.5 truncate text-sm">{t.name}{t.every_project && <Badge variant="outline" className="h-4 px-1.5 py-0 text-[11px]">every project</Badge>}</p>
                  {t.account && <p className="truncate text-[11px] text-muted-foreground">Account {t.account}</p>}
                </div>
                {(!t.every_project || isAdmin) && (
                  <>
                    <Button type="button" size="sm" variant="ghost" onClick={() => startReplacing(t)}>Replace</Button>
                    <Button type="button" size="icon" variant="ghost" className="h-8 w-8 text-muted-foreground hover:text-destructive" aria-label={`Delete ${t.name}`} disabled={remove.isPending} onClick={() => remove.mutate(t.id)}>
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </>
                )}
              </li>
            ))}
          </ul>
        )}
        {remove.isError && <p role="alert" className="text-xs text-destructive">{(remove.error as Error).message}</p>}
        <form
          className="space-y-3"
          // The dialog can be opened from inside the model's own form.
          onSubmit={(e) => { e.preventDefault(); e.stopPropagation(); if (secret.trim() && (replacing || name.trim())) save.mutate() }}
        >
          <p className="text-sm font-medium">{replacing ? `Replace ${replacing.name}` : "Add a token"}</p>
          {!replacing && (
            <Field label="Token name" required>
              <input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} placeholder="Team account" className={inputCls} />
            </Field>
          )}
          <Field label="Token" required>
            <input type="password" autoComplete="off" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder="hf_…" className={cn(inputCls, "font-mono text-xs")} spellCheck={false} />
            <p className="mt-1.5 text-[11px] text-muted-foreground/70">Make one on Hugging Face under Settings, Access Tokens. The right to read is enough.</p>
          </Field>
          {!replacing && isAdmin && (
            <label className="flex items-center justify-between gap-3 text-xs text-muted-foreground">
              Let every project use it
              <Switch checked={everyProject} onCheckedChange={setEveryProject} aria-label="Let every project use it" />
            </label>
          )}
          {save.isError && <p role="alert" className="text-xs text-destructive">{(save.error as Error).message}</p>}
          <div className="flex justify-end gap-2">
            {replacing && <Button type="button" variant="ghost" onClick={() => startReplacing(null)}>Cancel</Button>}
            <Button type="submit" disabled={!secret.trim() || (!replacing && !name.trim()) || save.isPending}>
              {save.isPending && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
              {replacing ? "Replace token" : "Save token"}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  )
}
