// Pure rules of the installed list as a table: the two views, the sort of a
// column, and which bulk actions fit a selection. No DOM, so the node unit
// tests drive them.
import { appActions } from './addonState.js'
import { updateView, upgradeAvailability } from './updateState.js'

export const VIEWS = ['list', 'table']
export const VIEW_KEY = 'localai.addons.view'
export const SORT_KEYS = ['name', 'state', 'version']

// A click on a header: ascending, then descending, then back to the order of
// the list (what needs a person first). A click on another header starts it
// ascending.
export function nextSort(sort, key) {
  if (!sort || sort.key !== key) return { key, dir: 'asc' }
  if (sort.dir === 'asc') return { key, dir: 'desc' }
  return null
}

export function ariaSort(sort, key) {
  if (!sort || sort.key !== key) return 'none'
  return sort.dir === 'asc' ? 'ascending' : 'descending'
}

// How much a row needs a person: a failure, then a decision (setup, an
// approval), then an update, then what is starting, running, off. A built-in
// page comes last. Ascending puts what needs a person first.
export function stateRank({ tile, attention = '', needsSetup = false, waitingApproval = false, updateVersion = '' }) {
  const app = tile.app
  if (!app) return 7
  if (attention === 'failed') return 0
  if (waitingApproval) return 1
  if (needsSetup) return 2
  if (updateVersion || app.update === 'update-pending') return 3
  if (app.state === 'starting') return 4
  if (app.state === 'running') return 5
  return 6
}

// Versions as people count them: 1.10.0 after 1.9.0. An add-on with no version
// (a built-in page) sorts as the lowest.
export function compareVersions(a, b, language) {
  const x = String(a || '')
  const y = String(b || '')
  if (!x || !y) return (x ? 1 : 0) - (y ? 1 : 0)
  return x.localeCompare(y, language || undefined, { numeric: true, sensitivity: 'base' })
}

// Sorts rows by a column. `describe(tile)` gives the facts of a row (see
// stateRank), `titleOf(tile)` its shown name. The sort is stable: rows that tie
// keep the order they had.
export function sortRows(rows, sort, { describe, titleOf, language }) {
  if (!sort) return rows
  const sign = sort.dir === 'desc' ? -1 : 1
  const value = {
    name: (a, b) => titleOf(a).localeCompare(titleOf(b), language || undefined, { sensitivity: 'base' }),
    state: (a, b) => stateRank({ tile: a, ...describe(a) }) - stateRank({ tile: b, ...describe(b) }),
    version: (a, b) => compareVersions(a.app && a.app.version, b.app && b.app.version, language),
  }[sort.key]
  if (!value) return rows
  return rows.map((tile, i) => ({ tile, i })).sort((x, y) => sign * value(x.tile, y.tile) || x.i - y.i).map(x => x.tile)
}

// Which add-ons of a selection each bulk action applies to. An action that
// fits none of them is not offered. `describe(tile)` gives { rec, waitingApproval }.
export function bulkTargets(selected, { isAdmin, describe }) {
  const out = { update: [], on: [], off: [], remove: [] }
  for (const tile of selected) {
    const app = tile.app
    if (!app) continue
    const facts = describe(tile)
    const acts = appActions(app)
    // A held upgrade is approved on its own: the plain update would be refused.
    if (!facts.waitingApproval && facts.rec && updateView(facts.rec.update).state === 'update-available' && upgradeAvailability(facts.rec, { isAdmin, pending: app.update === 'update-pending' }).startable) out.update.push(tile)
    if (isAdmin && acts.start) out.on.push(tile)
    if (isAdmin && acts.stop) out.off.push(tile)
    if (isAdmin && !(app.admin && app.admin.required)) out.remove.push(tile)
  }
  return out
}

// The rows of a bulk run that ended, by phase: how many did what.
export function bulkSummary(status) {
  const out = { total: 0, done: 0, failed: 0, working: 0, queued: 0 }
  for (const row of Object.values(status || {})) {
    out.total += 1
    if (row.phase in out) out[row.phase] += 1
  }
  return out
}
