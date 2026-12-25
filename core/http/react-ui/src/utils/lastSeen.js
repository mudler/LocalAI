// The last known copy of small, non-secret data (the instance branding, the
// identity files of Home), kept in this browser so the next visit draws them in
// the first frame instead of the defaults. The key has a version: a change of
// shape bumps it and the old copies are ignored. A read or a write that fails
// (storage blocked, full, or a broken value) answers null and changes nothing.
const VERSION = 1
const MAX_CHARS = 64 * 1024

const keyOf = (scope) => `localai.lastSeen.v${VERSION}.${scope}`

export function readLastSeen(scope) {
  try {
    const raw = globalThis.localStorage?.getItem(keyOf(scope))
    if (!raw) return null
    const parsed = JSON.parse(raw)
    return parsed && parsed.v === VERSION && parsed.data && typeof parsed.data === 'object' ? parsed.data : null
  } catch {
    return null
  }
}

export function writeLastSeen(scope, data) {
  try {
    const raw = JSON.stringify({ v: VERSION, data })
    if (raw.length > MAX_CHARS) return
    if (globalThis.localStorage?.getItem(keyOf(scope)) === raw) return
    globalThis.localStorage?.setItem(keyOf(scope), raw)
  } catch {
    /* storage blocked or full: the next visit starts from the defaults */
  }
}
