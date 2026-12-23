import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useAuth } from './AuthContext'
import { apiUrl } from '../utils/basePath'
import { pinsApi } from '../utils/pinsClient'
import { effectivePins } from '../utils/addonTiles'
import { loadPins, planForAll, planMove, planToggle } from '../utils/pinStore'

// What the shell needs to draw the sidebar pins and the drawer: the built-in
// catalog, the caller's pins, the pins for everyone and the caller's dismissals
// of those. All come from the server, so a pin follows the user across browsers.
// read says which lists came from the server: an unread one is never written.
const NONE = Object.freeze({
  status: 'idle', builtin: [], pinIds: [], globalIds: [], dismissedIds: [],
  read: Object.freeze({ pinIds: false, globalIds: false, dismissedIds: false }),
})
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
  // The lists a press has read or written since the last load began: that load
  // answers with what was there before, so it does not replace them.
  const touched = useRef(new Set())
  const signedIn = !loading && (!authEnabled || Boolean(user))

  // Changes the state now, so the next step of the same press sees it.
  const patch = useCallback((change) => {
    stateRef.current = { ...stateRef.current, ...change }
    setState(s => ({ ...s, ...change }))
  }, [])

  useEffect(() => {
    if (!signedIn) return undefined
    const ctl = new AbortController()
    touched.current = new Set()
    // Another account's lists are not shown, and never written.
    patch({ ...NONE, status: 'loading' })
    // With add-ons off the server answers 503 on these routes, so the shell does
    // not call them. An unreadable /api/features counts as on.
    const addonsOn = fetch(apiUrl('/api/features'), { signal: ctl.signal })
      .then(r => r.json())
      .then(f => f?.addons !== false)
      .catch(() => true)
    addonsOn
      .then(on => (on ? loadPins(pinsApi, ctl.signal) : NONE))
      .then(got => {
        if (ctl.signal.aborted) return
        const change = { status: 'ready', builtin: got.builtin, read: { ...got.read } }
        for (const list of Object.keys(PUT)) {
          if (touched.current.has(list)) change.read[list] = stateRef.current.read[list]
          else change[list] = got[list]
        }
        patch(change)
      })
      .catch(() => { if (!ctl.signal.aborted) patch({ status: 'error' }) })
    return () => ctl.abort()
  }, [signedIn, user?.id, patch])

  // Takes over lists that a press read from the server.
  const adopt = useCallback((lists) => {
    const change = { read: lists.read }
    for (const list of Object.keys(PUT)) {
      if (lists.read[list] && !stateRef.current.read[list]) { change[list] = lists[list]; touched.current.add(list) }
    }
    patch(change)
  }, [patch])

  // Writes one list at once on screen, and takes it back when the server says no.
  const save = useCallback(async (list, ids) => {
    const previous = stateRef.current[list]
    touched.current.add(list)
    patch({ [list]: ids })
    try {
      const saved = await pinsApi[PUT[list]](ids)
      patch({ [list]: saved, read: { ...stateRef.current.read, [list]: true } })
    } catch (error) {
      patch({ [list]: previous })
      throw error
    }
  }, [patch])

  // One press of the Pin button.
  const toggle = useCallback(async (id) => {
    const { lists, steps } = await planToggle(pinsApi, stateRef.current, id)
    adopt(lists)
    if (!steps) return { needsUnpin: true }
    for (const [list, ids] of steps) await save(list, ids)
    return { needsUnpin: false }
  }, [adopt, save])

  const toggleForAll = useCallback(async (id) => {
    const { lists, globalIds, write, full } = await planForAll(pinsApi, stateRef.current, id)
    adopt(lists)
    touched.current.add('globalIds')
    patch({ globalIds })
    if (write) await save('globalIds', write)
    return { full }
  }, [adopt, patch, save])

  const move = useCallback(async (id, delta) => {
    const { lists, ids } = await planMove(pinsApi, stateRef.current, id, delta)
    adopt(lists)
    await save('pinIds', ids)
  }, [adopt, save])

  const effectiveIds = useMemo(() => effectivePins(state), [state])
  const value = useMemo(() => ({ ...state, effectiveIds, toggle, toggleForAll, move }), [state, effectiveIds, toggle, toggleForAll, move])
  return <NavigationContext.Provider value={value}>{children}</NavigationContext.Provider>
}
