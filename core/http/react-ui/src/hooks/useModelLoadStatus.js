import { useCallback, useEffect, useRef, useState } from 'react'
import { usePolling } from './usePolling'
import { modelsApi } from '../utils/api'
import { loadStatusPollStart, loadStatusPollStep } from '../utils/modelLoadPhase'

// useModelLoadStatus polls GET /api/models/{id}/load-status while `enabled`,
// and returns the live load object, or null when no load runs (404) or the
// poll failed. The route is not admin-gated, so every user who waits for a
// model sees the phase of its load.
//
// The caller enables it only on a distributed server (loadStatusPollEnabled):
// other servers have no cold-load jobs. A 404 also stops the polling of this
// wait (see loadStatusPollStep); the next wait polls again.
export function useModelLoadStatus(model, enabled, intervalMs = 2000) {
  const [status, setStatus] = useState(null)
  const [stopped, setStopped] = useState(false)
  const pollState = useRef(loadStatusPollStart())
  const on = Boolean(enabled && model)
  useEffect(() => {
    if (on) return
    pollState.current = loadStatusPollStart()
    setStopped(false)
  }, [on])
  const poll = useCallback(async () => {
    try {
      const next = await modelsApi.loadStatus(model)
      pollState.current = loadStatusPollStep(pollState.current, { status: next })
      setStatus(next)
    } catch (error) {
      pollState.current = loadStatusPollStep(pollState.current, { error })
      setStatus(null)
      if (pollState.current.stopped) setStopped(true)
    }
  }, [model])
  usePolling(poll, intervalMs, { enabled: on && !stopped })
  return on ? status : null
}
