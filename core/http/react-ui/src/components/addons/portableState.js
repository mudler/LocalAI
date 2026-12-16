// Pure rules of the portable backup panel, so the node unit tests drive them
// without a browser. The owner is the authority for every answer; this module
// only shapes what the page asks and which buttons it offers.

// The most add-ons one request names, and the most bytes of an archive.
export const maxAddons = 64
export const maxArchive = 64 * 1024 * 1024
export const minPassphrase = 12

export function chunk(list, size) {
  const out = []
  for (let i = 0; i < list.length; i += size) out.push(list.slice(i, i + size))
  return out
}

// The strength of a passphrase is a hint, never a gate: the only rule the
// owner enforces is the length. Longer is better, so the hint reads the length.
//   short   under the minimum, the export stays locked
//   ok      the minimum
//   good    16 or more
//   strong  24 or more
export function passphraseLevel(passphrase) {
  const n = Array.from(passphrase || '').length
  if (n < minPassphrase) return { key: 'short', level: 0, length: n }
  if (n < 16) return { key: 'ok', level: 1, length: n }
  if (n < 24) return { key: 'good', level: 2, length: n }
  return { key: 'strong', level: 3, length: n }
}

export const passphraseValid = (passphrase) => passphraseLevel(passphrase).level > 0

// What an archive holds, seen from the page of one add-on. The owner restores
// every add-on of an archive and has no way to pick one, so the page of one
// add-on accepts an archive of exactly that add-on and refuses the others:
//   ''       the archive is exactly this add-on, or the page is not scoped
//   'other'  the archive has this add-on and others (names in `others`)
//   'absent' the archive holds other add-ons only
export function archiveScope(preview, addonId) {
  const ids = (preview?.addons || []).map(a => a.id)
  if (!addonId || !ids.length) return { kind: '', others: [] }
  const others = ids.filter(id => id !== addonId)
  if (!others.length) return { kind: '', others }
  return { kind: ids.includes(addonId) ? 'other' : 'absent', others }
}

// Whether the restore button can be pressed. The owner decides required
// mappings (blockers) and omissions; any edit invalidates its decision and
// the operator's earlier consent.
export function restoreReady(preview, { replace, addonId } = {}) {
  if (!preview?.restore_id || preview.blockers?.length) return false
  if (preview.addons?.some(a => a.unsupported)) return false
  if (archiveScope(preview, addonId).kind) return false
  return !preview.conflicts?.length || Boolean(replace)
}

// Rows of the export list, for the page of many add-ons: the installed
// records give the name and the state, the inventory gives the rest.
export function exportRows(inventory, installed) {
  const byId = new Map((installed || []).map(a => [a.id, a]))
  return (inventory || []).map(item => ({ ...item, record: byId.get(item.id) || null }))
}

// Selecting all skips what the owner cannot export and stops at the limit.
export function selectableIds(rows) {
  return rows.filter(r => !r.unsupported).map(r => r.id).slice(0, maxAddons)
}

export function formatFileSize(bytes) {
  const n = Number(bytes) || 0
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${Math.round(n / 102.4) / 10} KiB`
  return `${Math.round(n / (1024 * 102.4)) / 10} MiB`
}
