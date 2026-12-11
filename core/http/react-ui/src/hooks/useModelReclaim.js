import { useEffect, useState } from 'react'
import { storageApi } from '../utils/api'

const NONE = { status: 'loading', enabled: false, sufficient: true, byId: new Map() }

// What storage reclaim would do with each installed model, as the server plans
// it: the answer of a dry run with include_items.
//
//   status  'loading' until the first answer, then 'ready' or 'unavailable'
//
// It is 'unavailable' for a caller who may not read it, for an old server and
// in distributed mode, where the frontend does not reclaim models. The page
// then shows nothing of it. `refreshKey` changes when the answer may have:
// a model installed, removed, pinned or loaded.
export function useModelReclaim(enabled, refreshKey) {
  const [state, setState] = useState(NONE)

  useEffect(() => {
    if (!enabled) { setState({ ...NONE, status: 'unavailable' }); return undefined }
    let cancelled = false
    storageApi.modelStates()
      .then(plan => {
        if (cancelled) return
        if (!Array.isArray(plan?.items)) { setState({ ...NONE, status: 'unavailable' }); return }
        setState({
          status: 'ready',
          enabled: !!plan.enabled,
          sufficient: plan.sufficient !== false,
          byId: new Map(plan.items.map(item => [item.id, item])),
        })
      })
      .catch(() => { if (!cancelled) setState({ ...NONE, status: 'unavailable' }) })
    return () => { cancelled = true }
  }, [enabled, refreshKey])

  return state
}
