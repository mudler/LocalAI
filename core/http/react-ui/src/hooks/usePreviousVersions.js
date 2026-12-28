import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { previousVersionsApi } from '../utils/api'
import { rollbacksByChange } from '../utils/previousVersions'

// The previous versions the server keeps, for the History tab. The server says
// which one it can go back to; nothing here decides that. `changed` is a value
// that is new whenever the history is: a finished change can replace what is
// kept. A failed read keeps no list, so no button is offered from an old one.
export function usePreviousVersions(changed) {
  const [state, setState] = useState({ list: null, error: '' })
  const alive = useRef(true)
  const latest = useRef(0)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])

  const refresh = useCallback(async () => {
    latest.current += 1
    const turn = latest.current
    const set = (next) => { if (alive.current && turn === latest.current) setState(next) }
    try {
      set({ list: await previousVersionsApi.list(), error: '' })
    } catch (e) {
      set({ list: null, error: e.message || String(e) })
    }
  }, [])
  useEffect(() => { refresh() }, [refresh, changed])

  const byChange = useMemo(() => rollbacksByChange(state.list?.items), [state.list])
  return { ...state, byChange, refresh }
}
