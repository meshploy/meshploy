import type { ComponentProps } from "react"
import { inputCls } from "@/components/services/form-primitives"
import { cn } from "@/lib/utils"

/** The six digits of an authenticator app's code: anything else typed or pasted is dropped. */
export function CodeInput({ onChange, ...props }: Omit<ComponentProps<"input">, "onChange"> & { onChange: (code: string) => void }) {
  return (
    <input
      {...props}
      onChange={(e) => onChange(e.target.value.replace(/\D/g, "").slice(0, 6))}
      placeholder="000000"
      className={cn(inputCls, "font-mono tracking-widest")}
      inputMode="numeric"
      autoComplete="one-time-code"
    />
  )
}
