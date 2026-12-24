import test from 'node:test'
import assert from 'node:assert/strict'
import { configChanges, restoreState } from '../../src/utils/originalConfig.js'

test('original config: every changed, added and removed key is a change, with both values', () => {
  const current = {
    name: 'm', threads: 3, parameters: { model: 'm.gguf', temperature: 0.9 },
    stop: ['b', 'a'], empty: {}, mcp: { remote: 'x' }, cuda: null,
  }
  const original = {
    parameters: { temperature: 0.2, model: 'm.gguf', top_k: 40 }, name: 'm',
    stop: ['a', 'b'], context_size: 4096, mcp: 'off', cuda: false,
  }
  assert.deepEqual(configChanges(current, original), [
    { path: 'context_size', original: 4096 },
    { path: 'cuda', current: null, original: false },
    { path: 'empty', current: {} },
    { path: 'mcp', current: { remote: 'x' }, original: 'off' },
    { path: 'parameters.temperature', current: 0.9, original: 0.2 },
    { path: 'parameters.top_k', original: 40 },
    { path: 'stop', current: ['b', 'a'], original: ['a', 'b'] },
    { path: 'threads', current: 3 },
  ])
})

test('original config: the state is the changes, the reason there are none, or nothing', () => {
  const original_config = 'name: m\nstop: [{a: 1, b: 2}]\n'
  assert.deepEqual(restoreState({ config: 'name: m\n', original_config }).changes.map(c => c.path), ['stop'])
  assert.deepEqual(restoreState({ config: '# mine\nstop: [{b: 2, a: 1}]\nname: m\n', original_config }), { reason: 'same' })
  assert.deepEqual(restoreState({ config: 'name: [', original_config }), { reason: 'unreadable' })
  assert.deepEqual(restoreState({ config: 'name: m\n', original_config_missing: 'no-record' }), { reason: 'no-record' })
  assert.equal(restoreState({ config: 'name: m\n' }), null)
})
