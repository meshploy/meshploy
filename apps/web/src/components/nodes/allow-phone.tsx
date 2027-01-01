import { OptionSelect } from "@/components/layout/option-select"
import { CopyValue } from "@/components/domains/dns-records"
import { usePhoneAllowance } from "@/components/nodes/use-phone-allowance"

export function AllowPhone({ phone }: { phone: ReturnType<typeof usePhoneAllowance> }) {
  const { userId, members, allow, link, sent } = phone
  const name = members.data?.find((m) => m.user_id === userId)?.user_name
  const error = members.error ?? allow.error
  return (
    <div className="space-y-4">
      <p className="text-sm text-muted-foreground">
        The phone joins as this person&rsquo;s, with Tailscale&rsquo;s app. Until the mesh policy is enforced on the Access page, it reaches every machine on the mesh.
      </p>
      <OptionSelect label="Whose phone" value={userId} onChange={phone.pick}
        // Agents are members too, and have no email.
        options={(members.data ?? []).filter((m) => m.user_email).map((m) => ({ value: m.user_id, label: m.user_name }))} className="w-full sm:w-64" />
      {error && <p role="alert" className="text-xs text-destructive">{error.message}</p>}
      {sent ? (
        <div className="flex flex-wrap items-center gap-4 rounded-lg border border-border/60 bg-muted/20 p-4">
          <img src={sent.qr} alt="QR code of the link to open on the phone" className="size-36 rounded-md" />
          <div className="min-w-0 flex-1 space-y-2 text-sm">
            <p className="font-medium text-foreground">{name} can add one phone {timeLeft(sent.until)}, until {sent.until.toLocaleString([], { dateStyle: "medium", timeStyle: "short" })}</p>
            <p className="text-muted-foreground">They scan this on the phone, or open the link, and sign in there with their own account.</p>
            <p className="text-xs"><CopyValue value={link} /></p>
          </div>
        </div>
      ) : (
        <p className="text-sm text-muted-foreground">Choose whose phone, then allow it to get a link and a QR code.</p>
      )}
    </div>
  )
}

/** "in 24 hours", or minutes under the hour. */
function timeLeft(until: Date) {
  const minutes = Math.max(1, Math.round((until.getTime() - Date.now()) / 60_000))
  const say = new Intl.RelativeTimeFormat("en")
  return minutes < 60 ? say.format(minutes, "minute") : say.format(Math.round(minutes / 60), "hour")
}
