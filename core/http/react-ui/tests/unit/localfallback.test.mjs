import assert from 'node:assert/strict'
import test from 'node:test'
import { FIELD_BY_KEY, isChanged } from '../../src/utils/settingsSchema.js'
import { ownModels, runsLocally, workerCounts } from '../../src/utils/localPlacement.js'

// local_inference acts only on a distributed frontend. Settings.jsx leaves a
// `cluster` field out on a single install, where the server ignores the value.
test('the local fallback is a setting of a distributed frontend only', () => {
  const f = FIELD_BY_KEY.local_inference
  assert.equal(f.cluster, true)
  assert.deepEqual(f.options, ['disabled', 'auto'])
  assert.equal(f.default, 'disabled')
})

test('the local fallback is unchanged until an admin chooses a value', () => {
  const f = FIELD_BY_KEY.local_inference
  assert.equal(isChanged(f, { local_inference: 'disabled' }), false)
  assert.equal(isChanged(f, { local_inference: 'auto' }), true)
})

test('inference placement is a choice of two named options', () => {
  const f = FIELD_BY_KEY.local_inference
  assert.equal(f.label, 'Inference placement')
  // One name for each value the server accepts, in the same order.
  assert.deepEqual(f.choices.map(c => c.id), f.options)
  for (const c of f.choices) assert.ok(c.label && c.label !== c.id, `${c.id} needs a name`)
})

test('the worker count leaves out agent workers and workers that take no load', () => {
  const nodes = [
    { id: 'a', status: 'healthy' },
    { id: 'b', status: 'healthy', node_type: 'backend' },
    { id: 'c', status: 'draining', node_type: 'backend' },
    { id: 'd', status: 'offline', node_type: 'backend' },
    { id: 'e', status: 'pending', node_type: 'backend' },
    { id: 'f', status: 'healthy', node_type: 'agent' },
  ]
  assert.deepEqual(workerCounts(nodes), { total: 5, healthy: 2 })
  assert.deepEqual(workerCounts([]), { total: 0, healthy: 0 })
  assert.deepEqual(workerCounts(undefined), { total: 0, healthy: 0 })
})

test('this machine runs models only with the auto placement', () => {
  assert.equal(runsLocally({ local_inference: 'auto' }), true)
  assert.equal(runsLocally({ local_inference: 'disabled' }), false)
  assert.equal(runsLocally({}), false)
  assert.equal(runsLocally(null), false)
})

test('the models of this machine are those with a process here', () => {
  const rows = [
    { model_name: 'here', pid: 4242 },
    { model_name: 'on-a-worker', pid: null },
    { model_name: 'also-on-a-worker' },
  ]
  assert.deepEqual(ownModels(rows).map(r => r.model_name), ['here'])
  assert.deepEqual(ownModels(null), [])
})
