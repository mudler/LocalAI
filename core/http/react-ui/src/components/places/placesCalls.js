// The requests of the place picker (/api/addons/{id}/places). A change carries
// the own-session confirmation header, which only a same-origin fetch of this
// page can set. No React and no network: the node unit tests drive it.

const ADDON = /^[a-z][a-z0-9-]{0,63}$/

export function placesRequest(call) {
  const { op, addonId } = call || {}
  if (typeof addonId !== 'string' || !ADDON.test(addonId)) throw new TypeError('A places call needs an add-on')
  const path = `/api/addons/${encodeURIComponent(addonId)}/places`
  const json = { Accept: 'application/json' }
  const confirm = { ...json, 'Content-Type': 'application/json', 'X-LocalAI-Confirm': addonId }
  const need = (v, what) => { if (typeof v !== 'string' || !v) throw new TypeError(what); return v }
  switch (op) {
    case 'get': {
      const query = new URLSearchParams()
      if (call.resourceId) query.set('resource', call.resourceId)
      for (const p of call.purposes || []) query.append('purpose', p)
      if (call.refresh) query.set('refresh', 'true')
      const q = query.toString()
      return { method: 'GET', path: q ? `${path}?${q}` : path, headers: json }
    }
    case 'put':
      return { method: 'PUT', path, headers: confirm, body: { place: need(call.place, 'A place is needed'), answer: call.answer || 'me', ...(call.receives ? { receives: true } : {}) } }
    case 'test':
      return { method: 'POST', path: `${path}/test`, headers: confirm, body: { place: need(call.place, 'A place is needed') } }
    case 'delete':
      return { method: 'DELETE', path: `${path}/${encodeURIComponent(need(call.destinationId, 'A destination is needed'))}`, headers: confirm }
    case 'dropChannel': {
      const query = new URLSearchParams({ binding: need(call.binding, 'A connection is needed'), channel: need(call.channel, 'A channel is needed') })
      return { method: 'DELETE', path: `${path}/channels?${query}`, headers: confirm }
    }
  }
  throw new TypeError('Unknown places operation')
}
