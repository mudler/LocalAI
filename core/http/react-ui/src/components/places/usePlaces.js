import { useCallback, useEffect, useRef, useState } from 'react'
import { apiUrl } from '../../utils/basePath'
import { emitSetupChanged, subscribeSetup } from '../../addons/setupEvents'
import { placesRequest } from './placesCalls'

export async function sendPlaces(call) {
  const r = placesRequest(call)
  const res = await fetch(apiUrl(r.path), {
    method: r.method, headers: r.headers, credentials: 'same-origin',
    ...(r.body ? { body: JSON.stringify(r.body) } : {}),
  })
  let data = null
  try { data = await res.json() } catch { data = null }
  if (!res.ok) {
    const err = new Error(data?.error?.message || `HTTP ${res.status}`)
    err.status = res.status
    err.type = data?.error?.type || ''
    throw err
  }
  return data
}

// The places of one add-on. It reads again when the setup of the add-on changes
// (another picker, a Stop) and when the person comes back to the window, since
// a connection or a verification is often made in another tab. A read that
// fails after the first keeps what is shown, so content never flashes away.
export function usePlaces(addonId, { resourceId = '', purposes, enabled = true, revision } = {}) {
  const [data, setData] = useState(null)
  const [error, setError] = useState(null)
  const [loading, setLoading] = useState(enabled)
  const seq = useRef(0)
  const purposeKey = (purposes || []).join(',')

  const reload = useCallback(async (refresh = false) => {
    if (!enabled) return null
    const mine = ++seq.current
    setLoading(true)
    try {
      const next = await sendPlaces({ op: 'get', addonId, resourceId, purposes: purposeKey ? purposeKey.split(',') : [], refresh })
      if (mine !== seq.current) return null
      setData(next); setError(null)
      return next
    } catch (e) {
      if (mine === seq.current) setError(e)
      return null
    } finally {
      if (mine === seq.current) setLoading(false)
    }
  }, [addonId, resourceId, purposeKey, enabled])

  useEffect(() => { reload() }, [reload, revision])
  useEffect(() => {
    if (!enabled) return undefined
    const stop = subscribeSetup(addonId, () => reload())
    const back = () => { if (!document.hidden) reload() }
    window.addEventListener('focus', back)
    return () => { stop(); window.removeEventListener('focus', back) }
  }, [addonId, enabled, reload])

  // A write answers with the whole picker, so the page never shows a mix of
  // old and new.
  const write = useCallback(async (call) => {
    const next = await sendPlaces({ ...call, addonId })
    seq.current += 1
    setData(next); setError(null); setLoading(false)
    emitSetupChanged(addonId)
    return next
  }, [addonId])

  const test = useCallback(async (place) => {
    const result = await sendPlaces({ op: 'test', addonId, place })
    reload()
    return result
  }, [addonId, reload])

  return { data, error, loading, reload, write, test }
}
