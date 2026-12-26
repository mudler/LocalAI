// The speed rows of the quick setup (schema.speedRows, see
// utils/engineSettings.js): which rows apply to a model, the level each one
// reads from the saved options, and the one line each level shows. Pure
// functions, so the words and the counts can be tested without a page.
import { CUSTOM_PROFILE, readItem, readProfile } from './engineSettings.js'
import { switchReport } from './engineDefaults.js'

/** The id of the level a value map holds in a row (off, auto, max), or CUSTOM_PROFILE. */
export function rowLevel(schema, values, row) {
  const id = readProfile(schema, values, { set: row.set })
  return row.profiles.find(p => p.id === id)?.level || CUSTOM_PROFILE
}

/** How many switches of the row the value map sets one by one. */
export function setSwitches(schema, values, row) {
  return row.switches.filter(s => {
    const item = schema.items.find(i => i.id === s.id)
    return item && readItem(values, item) !== undefined
  }).length
}

// Whether the value map sets the Maximum option of the row.
function maxSet(schema, values, row) {
  const item = row.maxItem && schema.items.find(i => i.id === row.maxItem)
  return Boolean(item) && readItem(values, item) !== undefined
}

// The switches of a row the loaded model does not rule out. Without a report
// every switch counts.
function usable(row, report) {
  return row.switches.filter(s => switchReport(report, s.option)?.kind !== 'unused')
}

/**
 * Whether a row is drawn. A row with a switch set by hand always is, so
 * nothing the file holds is hidden. Otherwise the row must have a switch the
 * loaded model uses. A row for models that run partly from disk waits for the
 * memory fit of the loaded model to say it streams its experts or keeps a MoE
 * cache: the switch report alone cannot tell, since its steps are on for any
 * GPU and act only when experts stream.
 *
 *   report  the engine defaults of the loaded model (utils/engineDefaults)
 *   fit     the memory fit of the loaded model (utils/autofit), or null
 */
export function rowApplies(schema, values, row, report, fit = null) {
  if (setSwitches(schema, values, row) > 0 || maxSet(schema, values, row)) return true
  if (row.needs) return Boolean(fit?.streaming || fit?.cacheMiB > 0) && usable(row, report).length > 0
  return !report?.switches.size || usable(row, report).length > 0
}

/**
 * The line under a level, as a translation key below engineSettings.speed.line
 * and its parameters:
 *   off      plain llama.cpp for the row
 *   auto     what Automatic does here: the steps that are on for the loaded
 *            model, or, before one is loaded, how many steps the row has
 *   max      with a report that knows the row: how many of the Maximum
 *            steps are on for the loaded model (maxApplies); else the
 *            measured line of the row
 *   custom   switches set one by one
 */
export function rowLine(schema, values, row, level, report) {
  if (level === CUSTOM_PROFILE) return { key: 'custom', params: { count: setSwitches(schema, values, row) } }
  if (level === 'off') return { key: 'off', params: {} }
  const known = Boolean(report?.switches.size) && row.switches.some(s => report.switches.has(s.option))
  if (level === 'max') {
    const steps = row.switches.filter(s => s.maximum)
    if (!known) return { key: 'max', params: { count: steps.length } }
    // On by the Maximum option, or forced on by the older form (each switch true).
    const on = steps.filter(s => {
      const r = switchReport(report, s.option)
      return (r?.kind === 'maximum' && r.state === 'on') || (r?.kind === 'model' && report.switches.get(s.option).state === 'on')
    })
    return { key: 'maxApplies', params: { count: on.length, total: steps.length } }
  }
  if (!known) return { key: 'autoUnknown', params: { count: row.switches.length } }
  const on = row.switches.filter(s => {
    const r = switchReport(report, s.option)
    return r && (r.kind === 'auto' || r.kind === 'environment') && r.state === 'on'
  })
  const changes = on.filter(s => s.changesOutput).length
  if (on.length === 0) return { key: 'autoNone', params: {} }
  return { key: changes ? 'autoChanges' : 'auto', params: { count: on.length, changes } }
}

/**
 * The preset of the plain upstream link: every switch of every row off. It
 * is no profile, so applying it lists the changes and can be undone.
 */
export function plainUpstreamPreset(schema) {
  const settings = {}
  for (const row of schema.speedRows || []) for (const s of row.switches) settings[s.id] = false
  return { id: 'speedPlain', name: 'Plain upstream llama.cpp', description: '', settings, profile: false, set: '', clears: [], memory: {} }
}

/** Whether every speed row is already Off. */
export function allOff(schema, values) {
  return (schema.speedRows || []).length > 0 && schema.speedRows.every(r => rowLevel(schema, values, r) === 'off')
}

/**
 * The single switches of the Advanced fold, grouped by row: [{ row, items }]
 * in the order of the rows, then the switches of no row (steps for one kind
 * of hardware) under row null. The Maximum option of a row is no switch
 * here: only the max level of its row writes it.
 */
export function advancedGroups(schema) {
  const items = schema.items.filter(i => i.group === 'localai_patches')
  const out = (schema.speedRows || []).map(row => ({
    row: row.id, items: row.switches.map(s => items.find(i => i.id === s.id)).filter(Boolean),
  })).filter(g => g.items.length)
  const rest = items.filter(i => !i.speedRow && !i.maxOfRow)
  if (rest.length) out.push({ row: null, items: rest })
  return out
}
