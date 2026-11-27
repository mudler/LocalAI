import { useCallback, useState } from 'react'
import { usePolling } from './usePolling'
import { modelsApi } from '../utils/api'

// useModelLoadStatus polls GET /api/models/{id}/load-status while `enabled`,
// and returns the live load object, or null when no load runs (404, a server
// that is not distributed) or the poll failed. The route is not admin-gated,
// so every user who waits for a model sees the phase of its load.
export function useModelLoadStatus(model, enabled, intervalMs = 2000) {
  const [status, setStatus] = useState(null)
  const on = Boolean(enabled && model)
  const poll = useCallback(async () => {
    try {
      setStatus(await modelsApi.loadStatus(model))
    } catch {
      setStatus(null)
    }
  }, [model])
  usePolling(poll, intervalMs, { enabled: on })
  return on ? status : null
}
