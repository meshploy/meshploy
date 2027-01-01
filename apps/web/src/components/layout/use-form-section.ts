import { createContext, useContext, useEffect } from "react"

export type FormSection = { id: string; title: string }

export const SectionContext = createContext<
  ((section: FormSection) => () => void) | null
>(null)

export function useFormSection(id: string, title: string) {
  const register = useContext(SectionContext)
  useEffect(() => register?.({ id, title }), [id, title, register])
}
