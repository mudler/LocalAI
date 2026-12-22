import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useAuth } from './AuthContext'
import { apiUrl } from '../utils/basePath'
import { pinsApi } from '../utils/pinsClient'
import { ADMIN_PIN_CAP, effectivePins, moveOwnPin, pinSteps } from '../utils/addonTiles'

// What the shell needs to draw the sidebar pins and the drawer: the built-in
// catalog, the caller's pins, the pins for everyone and the caller's dismissals
// of those. All come from the server, so a pin follows the user across browsers.
const NONE = Object.freeze({ status: 'idle', builtin: [], pinIds: [], globalIds: [], dismissedIds: [] })
const PUT = Object.freeze({ pinIds: 'putPins', globalIds: 'putGlobal', dismissedIds: 'putDismissed' })
const NavigationContext = createContext(Object.freeze({
  ...NONE, effectiveIds: [],
  toggle: async () => ({ needsUnpin: false }), toggleForAll: async () => ({ full: false }), move: async () => {},
}))

// eslint-disable-next-line react-refresh/only-export-components
export function useNavigation() {
  return useContext(NavigationContext)
}

export function NavigationProvider({ children }) {
  const { loading, authEnabled, user } = useAuth()
  const [state, setState] = useState(NONE)
  const stateRef = useRef(state)
  stateRef.current = state
  const signedIn = !loading && (!authEnabled || Boolean(user))

  useEffect(() => {
    if (!signedIn) return undefined
    const ctl = new AbortController()
    setState(s => ({ ...s, status: 'loading' }))
    // With add-ons off the server answers 503 on these routes, so the shell does
    // not call them. An unreadable /api/features counts as on.
    const addonsOn = fetch(apiUrl('/api/features'), { signal: ctl.signal })
      .then(r => r.json())
      .then(f => f?.addons !== false)
      .catch(() => true)
    addonsOn
      .then(on => (on
        // All or nothing: pins for everyone without the dismissals would bring
        // back what the person removed.
        ? Promise.all([pinsApi.listBuiltin(ctl.signal), pinsApi.listPins(ctl.signal), pinsApi.listGlobal(ctl.signal), pinsApi.listDismissed(ctl.signal)])
        : [[], [], [], []]))
      .then(([builtin, pinIds, globalIds, dismissedIds]) => setState({ status: 'ready', builtin, pinIds, globalIds, dismissedIds }))
      .catch(() => { if (!ctl.signal.aborted) setState(s => ({ ...s, status: 'error' })) })
    return () => ctl.abort()
  }, [signedIn, user?.id])

  // Writes one list at once on screen, and takes it back when the server says no.
  const save = useCallback(async (list, ids) => {
    const previous = stateRef.current[list]
    setState(s => ({ ...s, [list]: ids }))
    try {
      const saved = await pinsApi[PUT[list]](ids)
      setState(s => ({ ...s, [list]: saved }))
    } catch (error) {
      setState(s => ({ ...s, [list]: previous }))
      throw error
    }
  }, [])

  // One press of the Pin button.
  const toggle = useCallback(async (id) => {
    const steps = pinSteps(id, stateRef.current)
    if (!steps) return { needsUnpin: true }
    for (const [list, ids] of steps) await save(list, ids)
    return { needsUnpin: false }
  }, [save])

  // Pin or unpin for everyone. The list is read first, so a pin that another
  // administrator set meanwhile is not dropped.
  const toggleForAll = useCallback(async (id) => {
    const now = await pinsApi.listGlobal()
    const pinned = stateRef.current.globalIds.includes(id)
    if (!pinned && !now.includes(id) && now.length >= ADMIN_PIN_CAP) return { full: true }
    const rest = now.filter(x => x !== id)
    await save('globalIds', pinned ? rest : [...rest, id])
    return { full: false }
  }, [save])

  const move = useCallback((id, delta) => save('pinIds', moveOwnPin(stateRef.current, id, delta)), [save])

  const effectiveIds = useMemo(() => effectivePins(state), [state])
  const value = useMemo(() => ({ ...state, effectiveIds, toggle, toggleForAll, move }), [state, effectiveIds, toggle, toggleForAll, move])
  return <NavigationContext.Provider value={value}>{children}</NavigationContext.Provider>
}
