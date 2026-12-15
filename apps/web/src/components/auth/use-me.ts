import { useQuery } from "@tanstack/react-query"
import { auth } from "@/lib/api"
import { useAuthStore } from "@/store/auth-store"

/** The person signed in. */
export function useMe() {
  const token = useAuthStore((s) => s.token)!
  return useQuery({
    queryKey: ["me"],
    queryFn: () => auth.getMe(token),
    staleTime: 5 * 60 * 1000,
  })
}
