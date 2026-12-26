import { useEffect, useState } from 'react'
import { resourcesApi } from '../utils/api'
import { hostMemoryFrom } from '../utils/runtimeMemory'

// The memory the quick setup sizes against (hostMemoryFrom): the memory kind
// of this server's GPU, its memory and the system memory, or, in a cluster,
// nothing of this server. Null until it answers, or when it fails; the quick
// setup then uses the schema's fallback kind.
export function useHostMemory() {
  const [memory, setMemory] = useState(null)
  useEffect(() => {
    let cancelled = false
    resourcesApi.get()
      .then(r => { const m = hostMemoryFrom(r); if (!cancelled && m) setMemory(m) })
      .catch(() => {})
    return () => { cancelled = true }
  }, [])
  return memory
}
