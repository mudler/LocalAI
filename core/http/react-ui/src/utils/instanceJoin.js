// What the Join another instance page decides, apart from drawing it. No React
// here, so the unit tests read it.

// The states the server reports, and the tone of the pill that shows each.
// ok: connected. warn: the state is moving, a person may need to wait or act.
// idle: paused on purpose. error: the join ended.
export const STATE_TONES = {
  connected: 'ok',
  connecting: 'warn',
  waiting_approval: 'warn',
  reconnecting: 'warn',
  stopping: 'warn',
  paused: 'idle',
  ended: 'error',
}

// The tone of a state. An unknown state reads as idle.
export const stateTone = state => STATE_TONES[state] || 'idle'

// No join yet, or left: the page asks for a link.
export const isIdle = state => !state || state === 'none' || state === 'left'

// The bounds of the offer numbers.
export const MAX_LOADS = 64
export const MAX_PERCENT = 100

// What a first join offers until the person changes it. 0 means no limit.
export const DEFAULT_OFFER = { enabled: true, max_loads: 0, memory_percent: 0 }

// A whole number in [0, max] from what a person typed, or null when it is not
// one (empty, a fraction, a negative, text).
export function wholeNumber(text, max) {
  const raw = String(text ?? '').trim()
  if (!/^\d+$/.test(raw)) return null
  const n = Number(raw)
  return n <= max ? n : null
}

// The offer from the fields of the form, as the server wants it. `fields` holds
// text for the two numbers. The answer is { offer, errors }; `offer` is null
// while a field is wrong, and `errors` names the fields (max_loads,
// memory_percent).
export function normaliseOffer(fields) {
  const errors = {}
  const maxLoads = wholeNumber(fields?.max_loads, MAX_LOADS)
  const memoryPercent = wholeNumber(fields?.memory_percent, MAX_PERCENT)
  if (maxLoads === null) errors.max_loads = true
  if (memoryPercent === null) errors.memory_percent = true
  if (Object.keys(errors).length > 0) return { offer: null, errors }
  return { offer: { enabled: Boolean(fields?.enabled), max_loads: maxLoads, memory_percent: memoryPercent }, errors }
}

// The form fields of an offer from the server (text for the numbers). A missing
// offer gives the defaults.
export function offerFields(offer) {
  const source = offer || DEFAULT_OFFER
  return {
    enabled: source.enabled !== false,
    max_loads: String(source.max_loads ?? 0),
    memory_percent: String(source.memory_percent ?? 0),
  }
}

// The body of POST /api/instance-join. It always carries an offer: the server
// refuses a join without one. Returns null while the offer fields are wrong.
export function joinBody({ link, nodeName, fields }) {
  const { offer } = normaliseOffer(fields)
  if (!offer) return null
  const body = { link: String(link || '').trim(), offer }
  const name = String(nodeName || '').trim()
  if (name) body.node_name = name
  return body
}

// Whether the offer fields differ from the offer the server holds.
export function offerChanged(fields, offer) {
  const { offer: next } = normaliseOffer(fields)
  if (!next) return true
  const held = { ...DEFAULT_OFFER, ...(offer || {}) }
  return next.enabled !== held.enabled || next.max_loads !== held.max_loads || next.memory_percent !== held.memory_percent
}

// How long after the join a failed attempt still counts as the first
// connection coming up. The worker reports `reconnecting` with an error
// ("tunnel: not attached yet") while it opens its first tunnel; that is not a
// failure until it lasts.
export const FIRST_CONNECT_GRACE_MS = 30000

// What the page shows for a status: { state, error }. Inside the grace period
// of a join, `connecting` and `reconnecting` both read as `connecting` and
// carry no error; after it the server's state and error show as they are.
// `now` is a time in milliseconds.
export function joinView(status, now = Date.now()) {
  const state = status?.state
  const error = status?.last_error || ''
  const joined = status?.joined_at ? Date.parse(status.joined_at) : NaN
  const early = Number.isFinite(joined) && now - joined < FIRST_CONNECT_GRACE_MS
  if (early && (state === 'connecting' || state === 'reconnecting')) return { state: 'connecting', error: '' }
  return { state, error }
}
