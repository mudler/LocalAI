import { useCallback, useState } from 'react'
import { nodesApi, resourcesApi } from '../utils/api'
import { readBatch, readHistory } from '../utils/nodeTelemetry'
import { usePolling } from './usePolling'

// The last hour of one source's readings. `key` is the worker id, or 'local'
// for this host. It is undefined until the first answer, null when the source
// has none, and a failed poll keeps what the last one gave: a blip must not
// blank a graph.
export function useTelemetryHistory(key, { enabled = true, intervalMs = 10_000 } = {}) {
  const [state, setState] = useState({ key: null, history: undefined })
  const read = useCallback(async () => {
    try {
      const answer = key === 'local' ? await resourcesApi.history() : await nodesApi.history(key)
      setState({ key, history: readHistory(answer) })
    } catch {
      setState(current => (current.key === key ? current : { key, history: null }))
    }
  }, [key])
  usePolling(read, intervalMs, { enabled: enabled && Boolean(key) })
  // Another worker's graph must never show under this one while it loads.
  return state.key === key ? state.history : undefined
}

// The downsampled hour of every worker and their sum, in one request. A point
// covers 90 s, so it is read at half a minute. Undefined until the first
// answer, null when the server has none; a failed poll keeps the last one.
export function useFleetHistory({ enabled = true, intervalMs = 30_000 } = {}) {
  const [batch, setBatch] = useState(undefined)
  const read = useCallback(async () => {
    try {
      const next = readBatch(await nodesApi.historyAll())
      if (next) setBatch(next)
    } catch {
      setBatch(current => current ?? null)
    }
  }, [])
  usePolling(read, intervalMs, { enabled })
  return batch
}
