import { useEffect, useState } from "react"
import { request } from "@/api"

export function usePublicOrigin() {
  const [origin, setOrigin] = useState<string | null>(null)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    const abort = new AbortController()
    request<{ public_origin: string }>("/api/public-origin", { cache: "no-store", signal: abort.signal })
      .then(result => { if (!abort.signal.aborted) setOrigin(result.public_origin || "") })
      .catch(() => { if (!abort.signal.aborted) setFailed(true) })
    return () => abort.abort()
  }, [])

  return { origin, failed }
}
