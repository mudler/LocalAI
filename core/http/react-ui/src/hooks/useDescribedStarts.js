import { useEffect, useMemo, useState } from 'react'
import { automationsApi } from '../utils/api'
import { describedStarts, setupEvent, setupPayload } from '../utils/automationDraft'

// Typing in a text choice asks the add-on once, not on every key.
const SETTLE_MS = 250

/**
 * Asks the add-on of the draft's event for the choices and the fields it lists
 * at run time, and merges them into the starts of the catalog. state is
 * 'idle', 'connection' (a connection must be chosen first), 'loading',
 * 'ready' or 'error'.
 */
export function useDescribedStarts(starts, d, lang) {
  const event = setupEvent(d, starts)
  const connection = event?.setup?.find((s) => s.type === 'connection')
  const waiting = !!connection && !d.start.setup?.[connection.name]
  const key = event?.describes && !waiting ? JSON.stringify([event.addon, event.type, setupPayload(d, event), lang]) : ''
  const [answer, setAnswer] = useState({ key: '', data: null, error: '' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    if (!key) return undefined
    let live = true
    const [addon, type, setup, language] = JSON.parse(key)
    const timer = setTimeout(() => {
      automationsApi.describe({ addon, type, setup }, language)
        .then((data) => { if (live) setAnswer({ key, data, error: '' }) })
        .catch((e) => { if (live) setAnswer({ key, data: null, error: e?.message || String(e) }) })
    }, SETTLE_MS)
    return () => { live = false; clearTimeout(timer) }
  }, [key, attempt])

  // The last answer for the same event and connection stays on screen while a
  // new one is asked, so a list does not empty under the pointer.
  const same = (() => {
    if (!key || !answer.key) return false
    const a = JSON.parse(answer.key)
    const b = JSON.parse(key)
    return a[0] === b[0] && a[1] === b[1] && a[3] === b[3] && (!connection || a[2][connection.name] === b[2][connection.name])
  })()
  const data = same ? answer.data : null
  const merged = useMemo(() => describedStarts(starts, event, data), [starts, event, data])
  const state = !event?.describes ? 'idle' : waiting ? 'connection' : answer.key !== key ? 'loading' : answer.error ? 'error' : 'ready'
  const error = state === 'error' ? answer.error : ''
  const describe = useMemo(() => ({
    state, error, retry: () => { setAnswer({ key: '', data: null, error: '' }); setAttempt((n) => n + 1) },
  }), [state, error])
  return { starts: merged, describe }
}
