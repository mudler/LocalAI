// How the sidebar pins are read and how a press turns into writes. The pin
// client is passed in, so a node test drives it. One rule holds throughout: a
// list is written only after it was read, because a write replaces it.
//
// `lists` is {pinIds, globalIds, dismissedIds, read}, where read says which of
// the three came from the server.

import { ADMIN_PIN_CAP, PIN_CAP, isPinned, moveOwnPin, pinSteps } from './addonTiles.js'

// The pins for everyone and the dismissals go together: admin pins without the
// dismissals would bring back what the person removed. So both are used only
// when both were read, and a failure leaves them empty.
const readEveryone = (api, signal) => Promise.all([api.listGlobal(signal), api.listDismissed(signal)])
  .then(([globalIds, dismissedIds]) => ({ globalIds, dismissedIds }), () => null)

// The first read. It fails when the built-in entries or the own pins do.
export async function loadPins(api, signal) {
  const [[builtin, pinIds], everyone] = await Promise.all([
    Promise.all([api.listBuiltin(signal), api.listPins(signal)]),
    readEveryone(api, signal),
  ])
  return {
    builtin, pinIds, ...(everyone || { globalIds: [], dismissedIds: [] }),
    read: { pinIds: true, globalIds: !!everyone, dismissedIds: !!everyone },
  }
}

// lists with what was not read before. It fails when the own pins cannot be
// read. The lists for everyone may stay unread (an older server has none).
export async function readMissing(api, lists) {
  const next = { ...lists, read: { ...lists.read } }
  if (!next.read.pinIds) {
    next.pinIds = await api.listPins()
    next.read.pinIds = true
  }
  if (!next.read.globalIds || !next.read.dismissedIds) {
    const everyone = await readEveryone(api)
    if (everyone) {
      Object.assign(next, everyone)
      next.read.globalIds = true
      next.read.dismissedIds = true
    }
  }
  return next
}

// One press of the Pin button. The press asks for the opposite of what the
// screen shows; if the server already has that, nothing is written. steps is
// null when the person is at the cap of their own pins.
export async function planToggle(api, lists, id, cap = PIN_CAP) {
  const want = !isPinned(id, lists)
  const fresh = await readMissing(api, lists)
  return { lists: fresh, steps: isPinned(id, fresh) === want ? [] : pinSteps(id, fresh, cap) }
}

// Pin or unpin for everyone. The list is always read first, so a pin that
// another administrator set meanwhile is not dropped. write is null when there
// is nothing to change. It fails while the dismissals cannot be read, because
// the new list would show without them.
export async function planForAll(api, lists, id, cap = ADMIN_PIN_CAP) {
  const want = !lists.globalIds.includes(id)
  const fresh = await readMissing(api, lists)
  if (!fresh.read.dismissedIds) throw new Error('the pins for everyone cannot be read')
  const now = await api.listGlobal()
  const plan = { lists: fresh, globalIds: now, write: null, full: false }
  if (now.includes(id) === want) return plan
  if (want && now.length >= cap) return { ...plan, full: true }
  return { ...plan, write: want ? [...now, id] : now.filter(x => x !== id) }
}

// The own pins after moving id by one place.
export async function planMove(api, lists, id, delta) {
  const fresh = await readMissing(api, lists)
  return { lists: fresh, ids: moveOwnPin(fresh, id, delta) }
}
