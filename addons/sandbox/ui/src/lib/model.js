// What the settings section draws, made from the answer of the status tool.
// Only an administrator gets the settings: the status tool says who asked.
const OPTIONS = ['auto', 'gvisor', 'kvm', 'vz', 'off', 'host']

// vz runs on a Mac only. Another host does not list it, unless it is the saved
// choice: an administrator whose saved choice fails still reads why.
const macOnly = (name, usable, setting) => name !== 'vz' || usable || setting === 'vz'

const text = (v) => (typeof v === 'string' ? v : '')

// The gVisor failure of a host or a container that does not let runsc make
// user namespaces: runsc starts, its child dies at once, and the sync file
// reads EOF. Only this family gets the AppArmor hint; any other reason is
// shown as it is, with no guess.
export function namespaceFailure(reason) {
  const r = text(reason)
  return /exit status 128/.test(r) && /cannot read client sync file/i.test(r)
}

// The documentation of the AppArmor profile and the container settings that
// gVisor needs.
export const GVISOR_DOCS = 'https://localai.io/features/addons/#the-sandbox-in-the-localai-container'

// The start limit and its range, or null when the answer has none.
function startLimitOf(v) {
  if (!v || typeof v !== 'object') return null
  const { minutes, min, max } = v
  if (![minutes, min, max, v.default].every(Number.isInteger)) return null
  return { minutes, min, max, default: v.default }
}

// What the status says about files shared between sandboxes, or null when the
// backend in use cannot share or the answer says nothing.
function sharedBaseOf(v) {
  if (!v || typeof v !== 'object' || v.supported !== true) return null
  const count = (n) => (Number.isInteger(n) && n >= 0 ? n : 0)
  return { enabled: v.enabled === true, chosen: v.chosen === true, shared: count(v.shared), copied: count(v.copied), fallback: text(v.fallback) }
}

// The minutes typed in the start limit field, or null when they are not a
// whole number in the range.
export function parseStartLimit(value, range) {
  const s = String(value).trim()
  if (!/^\d+$/.test(s)) return null
  const n = Number(s)
  return n >= range.min && n <= range.max ? n : null
}

export function settingsModel(status) {
  if (!status || typeof status !== 'object' || status.ok !== true || status.admin !== true) return { hidden: true }
  const setting = OPTIONS.includes(status.setting) ? status.setting : 'auto'
  const backends = (Array.isArray(status.backends) ? status.backends : [])
    .filter(b => b && typeof b === 'object' && macOnly(text(b.name), b.usable === true, setting))
    .map(b => ({ name: text(b.name), usable: b.usable === true, reason: text(b.reason), namespaceHint: b.usable !== true && b.name === 'gvisor' && namespaceFailure(b.reason) }))
  const showVz = backends.some(b => b.name === 'vz')
  const hostNotice = status.hostNotice === true
  return {
    hidden: false,
    setting,
    active: text(status.active),
    canRun: status.canRun === true,
    options: OPTIONS.filter(value => value !== 'vz' || showVz).map(value => ({ value })),
    backends,
    hostNotice,
    hostConfirmed: status.hostConfirmed === true,
    // The host needs the phrase before it can be chosen; once it is the choice
    // and confirmed, there is nothing more to type.
    needsHostConfirmation: status.hostConfirmed !== true && setting !== 'host',
    note: text(status.note),
    startLimit: startLimitOf(status.startLimit),
    sharedBase: sharedBaseOf(status.sharedBase),
  }
}

// What the main page shows to every user, made from the answer of the status
// tool. The state is "isolated" when gVisor or a virtual machine runs the
// code, "host" when commands run on this machine, "cannot" when no backend
// works and "unknown" when the answer cannot be read. The reasons of the
// backends that do not work come only with the answer for an administrator.
export function pageStatus(status) {
  if (!status || typeof status !== 'object' || status.ok !== true) return { state: 'unknown', backend: '', reasons: [] }
  const backend = text(status.active)
  const reasons = status.admin === true && Array.isArray(status.backends)
    ? status.backends.filter(b => b && typeof b === 'object' && b.usable !== true && text(b.reason) && macOnly(text(b.name), false, status.setting)).map(b => ({ name: text(b.name), reason: text(b.reason) }))
    : []
  if (status.canRun !== true) return { state: 'cannot', backend: '', reasons }
  if (status.hostNotice === true || backend === 'host') return { state: 'host', backend, reasons }
  return { state: 'isolated', backend, reasons }
}
