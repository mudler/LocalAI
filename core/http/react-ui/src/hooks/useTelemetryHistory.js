import { useCallback, useRef, useState } from 'react'
import { nodesApi, resourcesApi } from '../utils/api'
import { runBounded } from '../utils/nodeFleet'
import { readHistory, series, sumHistories } from '../utils/nodeTelemetry'
import { usePolling } from './usePolling'

// The last hour of one source's readings. It polls only while `enabled` (a
// detail page or an open inspector is on screen) and, like every poll here,
// stops while the tab is hidden. A failed read, or a backend that has no
// history, leaves `history` null and the pages draw no graph.
//
//   key     the worker id, or 'local' for this host
export function useTelemetryHistory(key, { enabled = true, intervalMs = 10_000 } = {}) {
  const [state, setState] = useState({ key: null, history: null })
  const read = useCallback(async () => {
    try {
      const answer = key === 'local' ? await resourcesApi.history() : await nodesApi.history(key)
      setState({ key, history: readHistory(answer) })
    } catch {
      setState({ key, history: null })
    }
  }, [key])
  usePolling(read, intervalMs, { enabled: enabled && Boolean(key) })
  // Another worker's graph must never show under this one while it loads.
  return state.key === key ? state.history : null
}

// The graphs of the roster: the generated tokens per second of every worker
// that reports a rate (one small graph per row) and their sum (the strip). One
// point is 30 s of history, so it is read at that rhythm. Above MAX_WORKERS the
// reads would cost too much and no graph is drawn.
//
//   returns { total: [numbers], byNode: Map(id -> [numbers and nulls]) }
const MAX_WORKERS = 32
const NONE = Object.freeze({ total: [], byNode: new Map() })
export function useFleetHistory(ids, { enabled = true, intervalMs = 30_000 } = {}) {
  const [state, setState] = useState(NONE)
  const idsRef = useRef(ids)
  idsRef.current = ids
  const wanted = ids.length > 0 && ids.length <= MAX_WORKERS
  const read = useCallback(async () => {
    const list = idsRef.current
    if (list.length === 0 || list.length > MAX_WORKERS) { setState(NONE); return }
    const results = await runBounded(list, 4, id => nodesApi.history(id))
    const histories = results.map(result => (result.status === 'fulfilled' ? readHistory(result.value) : null))
    setState({
      total: sumHistories(histories, 'tps'),
      byNode: new Map(list.map((id, index) => [id, series(histories[index], 'tps')])),
    })
  }, [])
  usePolling(read, intervalMs, { enabled: enabled && wanted })
  return wanted ? state : NONE
}
