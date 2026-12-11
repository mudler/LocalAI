// The requests behind sdk.reminders.settings, saveSettings, dismiss and test:
// the signed-in person's reminders for one resource of one add-on. The SDK
// names an operation and a resource; this module is the only place that turns
// them into a route, a method, a body and the own-session confirmation header.
// Add-on code never supplies an address or a header, and a call is always
// bound to the add-on that makes it.
//
// No React and no network: the node unit tests drive it directly.

const ADDON = /^[a-z][a-z0-9-]{0,63}$/
const RESOURCE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/

const need = (ok, what) => { if (!ok) throw new TypeError(what) }

// remindersRequest validates one call and returns { path, method, headers,
// body }. The server checks the values of a setting.
export function remindersRequest(call) {
  const { op, addonId, resourceId } = call || {}
  need(typeof addonId === 'string' && ADDON.test(addonId), 'A reminder call needs an add-on')
  need(typeof resourceId === 'string' && RESOURCE.test(resourceId), 'A resource identifier is required')
  const path = `/api/addons/${encodeURIComponent(addonId)}/reminders/${encodeURIComponent(resourceId)}`
  const json = { Accept: 'application/json' }
  const confirm = { ...json, 'X-LocalAI-Confirm': addonId }
  switch (op) {
    case 'get':
      return { method: 'GET', path, headers: json }
    case 'save': {
      const s = call.setting
      need(s !== null && typeof s === 'object', 'A reminder setting is an object')
      const { atTime, leadMinutes, summary, summaryAt, zone } = s
      return { method: 'PUT', path, headers: confirm, body: { atTime, leadMinutes, summary, summaryAt, zone, language: call.language } }
    }
    case 'dismiss':
      return { method: 'PUT', path, headers: confirm, body: { dismissed: true } }
    case 'test':
      return { method: 'POST', path: `${path}/test`, headers: confirm }
  }
  throw new TypeError('Unknown reminder operation')
}
