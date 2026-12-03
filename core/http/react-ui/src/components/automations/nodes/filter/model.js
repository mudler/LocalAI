// A Filter step: the run goes on past it only when its conditions hold. On
// a list (items, a dot path), it keeps the items that match and gives them
// on with their count; the run goes on only when one does. Its conditions
// read any field, also one that the steps before do not declare.
import { pathInputs } from '../paths/model.js'

export const PASSED = 'passed'

/** The input that holds the list of a filter on items: a list itself, or any value with the list inside it. */
export function itemsInput(items) {
  const [head, ...rest] = String(items || '').split('.')
  return head ? [{ path: head, type: rest.length ? 'any' : 'list' }] : []
}

export default {
  kind: 'filter',
  icon: 'filter',
  label: 'automations.kinds.filter',
  create: () => ({ config: { when: [] } }),
  autoLinks: true,
  dropsStaleLinks: true,
  // The editor keeps a condition that has no field yet; the server takes none.
  clean: (config) => {
    const when = (config.when || []).filter((c) => c.path?.trim()).map((c) => ({ ...c, path: c.path.trim() }))
    const items = (config.items || '').trim()
    const { items: _drop, ...rest } = config
    return items ? { ...rest, items, when } : { ...rest, when }
  },
  ports: (step) => {
    const c = step.config || {}
    if ((c.items || '').trim()) {
      return { takes: itemsInput(c.items.trim()), gives: [{ path: 'items', type: 'list', label: '' }, { path: 'count', type: 'number', label: '' }] }
    }
    return { takes: pathInputs({ paths: [{ when: c.when || [] }] }), gives: [{ path: PASSED, type: 'record', label: '' }] }
  },
  eachable: false,
}
