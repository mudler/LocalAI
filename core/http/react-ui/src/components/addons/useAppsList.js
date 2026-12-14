import { useContext, useEffect, useRef, useState } from 'react'
import { pollDelay } from '../catalog/catalogState'
import { RegistryContext } from '../../addons/registryContext'
import { useAuth } from '../../context/AuthContext'
import { FEATURE_ADDONS } from '../../utils/capabilities'
import { loadLastKnown, saveLastKnown } from './addonState'

// The apps every caller with the add-ons feature may use, for the list and for
// the page of one add-on. The owner decides what is listed. It is refreshed on
// a bounded cadence, slower in a hidden tab and backing off while the owner is
// unreachable. The tab keeps the last list it got for this person: a page
// loaded while the owner is busy has nothing in memory, and an empty page
// would read as "no add-ons", so the stored copy stands in, marked stale.
const browserStore = () => { try { return globalThis.sessionStorage || null } catch { return null } }

export function useAppsList(api) {
  const [storedState, setState] = useState({ status: 'loading', apps: [], error: null, stale: false })
  const [reload, setReload] = useState(0)
  const reloadRef = useRef(() => {})
  const { hasFeature, isAdmin, user, sessionEpoch } = useAuth()
  // Without the feature there is no list to read and the route would answer 403.
  const canList = hasFeature(FEATURE_ADDONS)
  // The add-on registry does not read the list again while this tab is open:
  // every list read here is handed to it.
  const registry = useContext(RegistryContext)
  const actor = JSON.stringify([user?.id, sessionEpoch, isAdmin, canList])
  const scope = useRef(actor)
  scope.current = actor
  const state = storedState.actor === actor ? storedState : { status: 'loading', apps: [], error: null, stale: false }
  const ingest = registry?.ingest

  // Poll with a timer chain: one request at a time, aborted on unmount. A
  // refresh asked for while one is in flight runs right after it, so there is
  // never more than one chain.
  useEffect(() => {
    if (!canList) { setState({ actor, status: 'ready', apps: [], error: null, stale: false }); return undefined }
    const current = () => scope.current === actor
    const ctl = new AbortController()
    let timer = null
    let failures = 0
    let alive = true
    let inflight = false
    let queued = false
    const tick = async () => {
      if (inflight) { queued = true; return }
      inflight = true
      try {
        const read = await api.apps.read(ctl.signal)
        const apps = read.apps
        failures = 0
        if (alive && current()) {
          setState({ actor, status: 'ready', apps, blocked: read.blockedShares || [], error: null, stale: false })
          ingest?.(apps)
          const store = browserStore()
          if (store) saveLastKnown(store, actor, apps)
        }
      } catch (error) {
        if (!alive || !current() || (error && error.name === 'AbortError')) return
        failures += 1
        // Keep what was on screen and say it may be out of date. A page that
        // has nothing yet takes the copy this tab stored, so a refresh during
        // an upgrade does not show an empty page.
        const store = browserStore()
        const remembered = store ? loadLastKnown(store, actor) : null
        setState(s => {
          const kept = s.actor === actor && s.status === 'ready' ? s.apps : remembered
          return { actor, status: kept ? 'ready' : 'error', apps: kept || [], blocked: (s.actor === actor && s.blocked) || [], error, stale: true }
        })
      } finally {
        inflight = false
      }
      if (!alive || !current()) return
      const wait = queued ? 0 : pollDelay(failures, typeof document !== 'undefined' && document.hidden)
      queued = false
      clearTimeout(timer)
      timer = setTimeout(tick, wait)
    }
    reloadRef.current = () => { if (inflight) { queued = true } else { clearTimeout(timer); tick() } }
    tick()
    return () => { alive = false; ctl.abort(); clearTimeout(timer) }
  }, [api, reload, canList, actor, ingest])

  const retry = () => { setState({ status: 'loading', apps: [], error: null, stale: false }); setReload(n => n + 1) }

  return { state, actor, scope, canList, reloadRef, retry }
}
