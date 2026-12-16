// The setup of an add-on with the person (its delegation and the agents that
// work for it) changes only in the host's own pages. An add-on page that shows
// where it stands asks to hear of a change (sdk.delegation.onSetupChanged) and
// reads delegation.get again. The event carries nothing: an add-on learns only
// what delegation.get tells it, which is what the person granted.
//
// No React: the node unit tests drive it directly.

const listeners = new Map()

// subscribeSetup calls fn after each change of the add-on's setup. It returns
// the function that stops it.
export function subscribeSetup(addonId, fn) {
  if (typeof fn !== 'function') throw new TypeError('A listener must be a function')
  const id = String(addonId)
  let set = listeners.get(id)
  if (!set) listeners.set(id, set = new Set())
  // Each subscription is its own entry, so the same function twice is two.
  const entry = () => fn()
  set.add(entry)
  return () => {
    set.delete(entry)
    if (set.size === 0 && listeners.get(id) === set) listeners.delete(id)
  }
}

// emitSetupChanged tells the pages of one add-on that its setup changed. A
// listener that throws does not stop the others.
export function emitSetupChanged(addonId) {
  const set = listeners.get(String(addonId))
  if (!set) return 0
  let n = 0
  for (const fn of [...set]) {
    try { fn(); n++ } catch { /* an add-on's listener never breaks the host */ }
  }
  return n
}

// The address of the place where the person sets an add-on up: its details,
// with the setup asked for. role names the agent role to look at first.
const ADDON = /^[a-z][a-z0-9-]{0,63}$/
const KEY = /^[a-z][a-z0-9-]{0,31}$/

export function addonSetupAddress(addonId, role = '') {
  if (!ADDON.test(String(addonId))) throw new TypeError('An add-on is required')
  const base = `/app/addons?detail=${encodeURIComponent(addonId)}&setup=1`
  return role ? `${base}&role=${encodeURIComponent(role)}` : base
}

export function validSetupRole(role) {
  return role === undefined || role === null || role === '' || (typeof role === 'string' && KEY.test(role))
}
