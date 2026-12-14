import { useCallback, useEffect, useRef, useState } from 'react'
import { nodesApi, resourcesApi } from '../utils/api'
import { readDaily } from '../utils/history'
import { LIVE_POLL_MS, readBatch, readHistory } from '../utils/nodeTelemetry'
import { usePolling } from './usePolling'

// A failed poll can leave every response object unchanged. Expire live
// readings and update sample age independently, without extra HTTP calls.
export function useReadingClock(enabled) {
  const [, tick] = useState(0)
  usePolling(() => tick(n => n + 1), 1000, { enabled, immediate: false })
  return Date.now()
}

// Polls `read`, and reads at once when it changes: another worker, window or
// range must not wait for the next tick.
function useSourcePolling(read, intervalMs, enabled) {
  usePolling(read, intervalMs, { enabled, immediate: false })
  useEffect(() => { if (enabled) void read() }, [read, enabled])
}

// One source's readings over a window (the last hour by default). `key` is the
// worker id, or 'local' for this host. It is undefined until the first answer,
// null when the source has none, and a failed poll keeps what the last one
// gave: a blip must not blank a graph.
export function useTelemetryHistory(key, { enabled = true, window = '1h', intervalMs = window === '1h' ? LIVE_POLL_MS : 60_000 } = {}) {
  const [state, setState] = useState({ source: null, history: undefined })
  const source = `${key} ${window}`
  const wanted = useRef(source)
  wanted.current = source
  const read = useCallback(async () => {
    try {
      const answer = key === 'local' ? await resourcesApi.history(window) : await nodesApi.history(key, window)
      // A slow answer of the source that was asked before is dropped.
      if (wanted.current === source) setState({ source, history: readHistory(answer) })
    } catch {
      if (wanted.current !== source) return
      setState(current => (current.source === source ? current : { source, history: null }))
    }
  }, [key, window, source])
  useSourcePolling(read, intervalMs, enabled && Boolean(key))
  // Another worker's graph must never show under this one while it loads.
  return state.source === source ? state.history : undefined
}

// The stored days of one source: the worker id, 'local' for this host, or
// 'cluster' for all workers. `data` is undefined while loading.
export function useDailyHistory(key, days) {
  const source = `${key} ${days}`
  const [state, setState] = useState({ source: null, data: undefined, error: null })
  const wanted = useRef(source)
  wanted.current = source
  const read = useCallback(async () => {
    try {
      let answer
      if (key === 'local') answer = await resourcesApi.daily(days)
      else if (key === 'cluster') answer = await nodesApi.dailyAll(days)
      else answer = await nodesApi.daily(key, days)
      const data = readDaily(answer)
      if (!data) throw new Error('unexpected answer')
      if (wanted.current === source) setState({ source, data, error: null })
    } catch (error) {
      if (wanted.current !== source) return
      setState(current => (current.source === source && current.data ? current : { source, data: undefined, error }))
    }
  }, [key, days, source])
  useSourcePolling(read, 60_000, true)
  return state.source === source ? { data: state.data, error: state.error, retry: read } : { data: undefined, error: null, retry: read }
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
