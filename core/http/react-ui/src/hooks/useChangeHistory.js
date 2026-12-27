import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { updateRunsApi } from '../utils/api'
import { runsUnavailable } from '../utils/upgradeRun'
import { historyEntries } from '../utils/changes'

// The server keeps the newest 200 runs, so this is all of them.
const RUNS = 200

// Everything that changed on this server, for the History tab: the update runs,
// dismissed ones too, and the records of the single operations (`feed` is
// useActivityFeed). Each source fails on its own and says so.
export function useChangeHistory({ feed, userNames }) {
  const [state, setState] = useState({ runs: [], loaded: false, error: '' })
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])

  const readRuns = useCallback(async () => {
    try {
      const out = await updateRunsApi.list(RUNS, { dismissed: true })
      if (alive.current) setState({ runs: Array.isArray(out?.runs) ? out.runs : [], loaded: true, error: '' })
    } catch (e) {
      // A server that keeps no runs has none to miss.
      if (alive.current) setState(prev => ({ runs: prev.runs, loaded: true, error: runsUnavailable(e) ? '' : (e.message || String(e)) }))
    }
  }, [])
  const { fetchHistory, history, operations } = feed
  const refresh = useCallback(() => Promise.all([readRuns(), fetchHistory()]), [readRuns, fetchHistory])
  useEffect(() => { refresh() }, [refresh])

  const entries = useMemo(() => historyEntries({ runs: state.runs, records: history, operations, userNames }), [state.runs, history, operations, userNames])
  return {
    runs: state.runs,
    entries,
    loaded: state.loaded && feed.historyLoaded,
    runsLoaded: state.loaded,
    runsError: state.error,
    recordsError: feed.historyError || '',
    retention: feed.retention,
    refresh,
  }
}
