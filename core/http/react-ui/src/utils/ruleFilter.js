// Which rules the Rules view shows: a text search on the model name (and the
// model an alias points at), a kind, and "needs attention". Pure, so the list,
// its counts and a unit test read the same thing.

import { ruleKind } from './swarm.js'

export const KIND_FILTERS = ['placement', 'autoscale', 'spread', 'inactive']

// A rule needs attention when it has no effect or cannot be met: another rule
// shadows it, its alias points at nothing, or the reconciler could not satisfy
// it and has not retried yet. `now` is passed so a test can fix the clock.
export function ruleProblem(rule, now = Date.now()) {
  if (rule.shadowed) return 'shadowed'
  const governs = rule.target_model && rule.target_model !== rule.model_name
  if (rule.model_is_alias && !governs) return 'alias'
  const until = rule.unsatisfiable_until ? new Date(rule.unsatisfiable_until).getTime() : 0
  if (until > now) return 'unsatisfiable'
  return null
}

export function filterRules(rules, { query = '', kind = 'all', attention = false, now = Date.now() } = {}) {
  const text = query.trim().toLowerCase()
  return rules.filter(rule => {
    if (kind !== 'all' && ruleKind(rule) !== kind) return false
    if (attention && !ruleProblem(rule, now)) return false
    if (!text) return true
    return `${rule.model_name || ''} ${rule.target_model || ''}`.toLowerCase().includes(text)
  })
}

export function kindCounts(rules) {
  const counts = { all: rules.length }
  for (const kind of KIND_FILTERS) counts[kind] = 0
  for (const rule of rules) counts[ruleKind(rule)] += 1
  return counts
}
