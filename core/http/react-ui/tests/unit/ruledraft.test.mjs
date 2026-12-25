// The placement rule draft (reducer and config) and the Rules view's filter.
// Pure data, no browser.
import test from 'node:test'
import assert from 'node:assert/strict'

const draft = await import('../../src/utils/ruleDraft.js')
const filter = await import('../../src/utils/ruleFilter.js')

test('a new draft starts as a placement rule with one replica asked', () => {
  const d = draft.draftFromRule(undefined)
  assert.equal(d.mode, 'placement')
  assert.equal(d.modelName, '')
  assert.deepEqual(d.selector, {})
  assert.equal(d.minReplicas, 1)
  assert.equal(draft.isDraftValid(d), false)
})

test('a saved rule gives its mode, selector and thresholds back', () => {
  const spread = draft.draftFromRule({ model_name: 'a', spread_all: true })
  assert.equal(spread.mode, 'spread')
  const auto = draft.draftFromRule({ model_name: 'b', min_replicas: 2, max_replicas: 3, node_selector: '{"gpu":"4090"}', route_policy: 'prefix_cache', min_prefix_match: 0.5 })
  assert.equal(auto.mode, 'autoscaling')
  assert.deepEqual(auto.selector, { gpu: '4090' })
  assert.equal(auto.minPrefix, 0.5)
  // The deep link from Failover: a model and two replicas, nothing else.
  assert.equal(draft.draftFromRule({ model_name: 'k', min_replicas: 2, max_replicas: 0 }).mode, 'autoscaling')
})

test('the reducer sets fields and edits the selector without mutating', () => {
  const start = draft.draftFromRule({ model_name: 'a', node_selector: { zone: 'a' } })
  const set = draft.draftReducer(start, { type: 'set', field: 'minReplicas', value: 4 })
  assert.equal(set.minReplicas, 4)
  const added = draft.draftReducer(start, { type: 'selector/add', key: 'gpu', value: 'x' })
  assert.deepEqual(added.selector, { zone: 'a', gpu: 'x' })
  assert.deepEqual(start.selector, { zone: 'a' })
  const removed = draft.draftReducer(added, { type: 'selector/remove', key: 'zone' })
  assert.deepEqual(removed.selector, { gpu: 'x' })
  assert.equal(draft.draftReducer(start, { type: 'nope' }), start)
})

test('validity follows the mode', () => {
  const base = draft.draftFromRule({ model_name: 'a' })
  assert.equal(draft.isDraftValid(base), false)
  assert.equal(draft.isDraftValid({ ...base, selector: { a: 'b' } }), true)
  assert.equal(draft.isDraftValid({ ...base, mode: 'spread' }), true)
  assert.equal(draft.isDraftValid({ ...base, mode: 'autoscaling', minReplicas: 0, maxReplicas: 0 }), false)
  assert.equal(draft.isDraftValid({ ...base, mode: 'autoscaling', minReplicas: 0, maxReplicas: 2 }), true)
  assert.equal(draft.isDraftValid({ ...draft.draftFromRule(undefined), mode: 'spread' }), false)
})

test('the config zeroes what another mode owns', () => {
  const auto = { ...draft.draftFromRule({ model_name: 'a', min_replicas: 2, max_replicas: 3 }), mode: 'spread' }
  const config = draft.draftToConfig(auto)
  assert.equal(config.spread_all, true)
  assert.equal(config.min_replicas, 0)
  assert.equal(config.max_replicas, 0)
  assert.equal(config.node_selector, undefined)
  const placed = draft.draftToConfig(draft.draftFromRule({ model_name: 'b', node_selector: { gpu: '1' }, route_policy: 'round_robin' }))
  assert.deepEqual(placed.node_selector, { gpu: '1' })
  assert.equal(placed.route_policy, 'round_robin')
  assert.equal(placed.spread_all, false)
})

const NOW = Date.parse('2026-12-24T12:00:00Z')
const rules = [
  { id: '1', model_name: 'qwen3-8b', min_replicas: 2, max_replicas: 3, node_selector: { gpu: '4090' } },
  { id: '2', model_name: 'llama-3.3-70b', node_selector: { gpu: '4090' }, shadowed: true },
  { id: '3', model_name: 'bge-m3', spread_all: true },
  { id: '4', model_name: 'flux', node_selector: { zone: 'b' }, unsatisfiable_until: '2026-12-24T12:10:00Z' },
  { id: '5', model_name: 'gpt-4o', model_is_alias: true },
  { id: '6', model_name: 'old', node_selector: { zone: 'b' }, unsatisfiable_until: '2026-12-24T11:00:00Z' },
]

test('a problem is shadowed, a broken alias or an unmet rule that has not retried', () => {
  assert.equal(filter.ruleProblem(rules[1], NOW), 'shadowed')
  assert.equal(filter.ruleProblem(rules[3], NOW), 'unsatisfiable')
  assert.equal(filter.ruleProblem(rules[4], NOW), 'alias')
  assert.equal(filter.ruleProblem({ ...rules[4], target_model: 'real' }, NOW), null)
  assert.equal(filter.ruleProblem(rules[5], NOW), null)
  assert.equal(filter.ruleProblem(rules[0], NOW), null)
})

test('the filter searches names, picks a kind and keeps problems', () => {
  const ids = options => filter.filterRules(rules, { ...options, now: NOW }).map(r => r.id)
  assert.deepEqual(ids({}), ['1', '2', '3', '4', '5', '6'])
  assert.deepEqual(ids({ query: ' QWEN ' }), ['1'])
  assert.deepEqual(ids({ kind: 'placement' }), ['2', '4', '6'])
  assert.deepEqual(ids({ kind: 'spread' }), ['3'])
  assert.deepEqual(ids({ attention: true }), ['2', '4', '5'])
  assert.deepEqual(ids({ attention: true, kind: 'placement' }), ['2', '4'])
  assert.deepEqual(ids({ query: 'zzz' }), [])
  // An alias is found by the model it points at.
  assert.deepEqual(filter.filterRules([{ id: 'a', model_name: 'chat', target_model: 'llama-3' }], { query: 'llama' }).map(r => r.id), ['a'])
})

test('the kind counts cover every rule', () => {
  assert.deepEqual(filter.kindCounts(rules), { all: 6, placement: 3, autoscale: 1, spread: 1, inactive: 1 })
})
