import { namedChoice, readItem } from './engineSettings.js'

// The llama.cpp prefill budget as one plain choice: keep the other chats
// responsive while a long prompt is read (On, the adaptive budget), read
// prompts in whole batches (Off), or leave it to the server (Default, shown
// as what it resolves to). A fixed number of tokens is On for experts.

export const PREFILL_BUDGET_ID = 'options.prefill_budget'
const PAGED_ID = 'options.paged_kv'

// The values the choice writes: the named values of the setting.
export const PREFILL_ON = 'auto'
export const PREFILL_OFF = '0'

/** The choice a value reads as: '' (not set), PREFILL_ON (auto or a number) or PREFILL_OFF. */
export function prefillChoice(item, value) {
  if (value === undefined || value === null || value === '') return ''
  return namedChoice(item, value) === PREFILL_OFF ? PREFILL_OFF : PREFILL_ON
}

/** The fixed number of tokens a value holds, or '' for a named value or none. */
export function prefillTokens(item, value) {
  if (value === undefined || value === null) return ''
  return namedChoice(item, value) === undefined ? String(value) : ''
}

/**
 * What the unset setting resolves to, 'on' or 'off':
 *   - off while the draft turns paged serving off, whatever was loaded;
 *   - else what the loaded model reported, when its default was used;
 *   - else the schema's default (a named value: auto is on, 0 is off).
 * report is the engine defaults report (utils/engineDefaults readEngineDefaults).
 */
export function prefillDefault(schema, values, item, report) {
  const paged = schema?.items?.find(i => i.id === PAGED_ID)
  if (paged && readItem(values, paged) === false) return 'off'
  const loaded = report?.switches?.get('prefill_budget')
  if (loaded && loaded.setBy === 'default' && (loaded.state === 'on' || loaded.state === 'off')) return loaded.state
  return namedChoice(item, item.default) === PREFILL_ON ? 'on' : 'off'
}
