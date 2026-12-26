import { useEffect, useState } from 'react'
import { resourcesApi } from '../utils/api'

// The memory kind of this server's GPU (unified, discrete or system) and the
// memory a model can use, from the `memory` block of GET /api/resources:
// { kind, device, total, ram }. ram is the system memory (the `ram` block),
// 0 when it is not known; on a discrete GPU total is the VRAM. Null until it
// answers, or when it fails; the quick setup then uses the schema's fallback
// kind.
export function useHostMemory() {
  const [memory, setMemory] = useState(null)
  useEffect(() => {
    let cancelled = false
    resourcesApi.get()
      .then(r => { if (!cancelled && r?.memory?.kind) setMemory({ ...r.memory, ram: Number(r.ram?.total) || 0 }) })
      .catch(() => {})
    return () => { cancelled = true }
  }, [])
  return memory
}
