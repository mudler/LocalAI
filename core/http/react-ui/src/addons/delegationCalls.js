// The requests behind the "Your choices" section of an add-on's details: the
// connection and the model that the person delegates to one add-on, for the
// delegated host operations (connector.notify, connector.actions,
// model.chat). A change carries the own-session confirmation header, which
// only a same-origin fetch of this page can set; a tool or an API key cannot.
//
// No React and no network: the node unit tests drive it directly.

const ADDON = /^[a-z][a-z0-9-]{0,63}$/

const need = (ok, what) => { if (!ok) throw new TypeError(what) }
const name = (v) => v === undefined || v === null ? '' : String(v)

// delegationRequest validates one call and returns { path, method, headers,
// body }.
export function delegationRequest(call) {
  const { op, addonId } = call || {}
  need(typeof addonId === 'string' && ADDON.test(addonId), 'A delegation call needs an add-on')
  const path = `/api/addons/${encodeURIComponent(addonId)}/delegation`
  const json = { Accept: 'application/json' }
  const confirm = { ...json, 'Content-Type': 'application/json', 'X-LocalAI-Confirm': addonId }
  switch (op) {
    case 'get':
      return { method: 'GET', path, headers: json }
    case 'set': {
      const binding = name(call.binding), model = name(call.model)
      need(binding.length <= 128 && model.length <= 255, 'The choice is too long')
      return { method: 'PUT', path, headers: confirm, body: { binding, model } }
    }
    case 'clear':
      return { method: 'DELETE', path, headers: confirm }
  }
  throw new TypeError('Unknown delegation operation')
}

// asksFor tells which choices an add-on asks for: a connection (to message the
// person and read the answers) and a model.
export function asksFor(delegable) {
  const list = Array.isArray(delegable) ? delegable : []
  return {
    connection: list.includes('connector.notify') || list.includes('connector.actions'),
    model: list.includes('model.chat'),
  }
}

// bindingNote says why a chosen connection cannot carry a message now, or ''.
export function bindingNote(binding) {
  if (!binding) return ''
  if (!binding.enabled) return 'off'
  if (!binding.notifyChat) return 'noChat'
  return ''
}
