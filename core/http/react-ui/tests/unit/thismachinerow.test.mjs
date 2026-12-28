import test from 'node:test'
import assert from 'node:assert/strict'
import { thisMachineRow } from '../../src/components/swarm/thisMachineRow.js'

const GB = 1024 ** 3

test('this machine row: GPU memory and loaded models come from the host readings', () => {
  const row = thisMachineRow({
    resources: { type: 'gpu', aggregate: { total_memory: 24 * GB, free_memory: 8 * GB }, ram: { total: 64 * GB, available: 32 * GB } },
    rows: [
      { model_name: 'alpha', pid: 11 },
      { model_name: 'remote-model', pid: null },
    ],
  })
  assert.equal(row.memory.kind, 'gpu')
  assert.equal(row.memory.total, 24 * GB)
  assert.equal(row.memory.used, 16 * GB)
  assert.equal(row.percent, 67)
  assert.equal(row.modelCount, 1)
  assert.deepEqual(row.modelNames, ['alpha'])
})

test('this machine row: falls back to system memory without a GPU', () => {
  const row = thisMachineRow({ resources: { ram: { total: 16 * GB, available: 4 * GB } }, rows: [] })
  assert.equal(row.memory.kind, 'ram')
  assert.equal(row.memory.used, 12 * GB)
  assert.equal(row.modelCount, 0)
})

test('this machine row: no readings give no memory, and no actions ever', () => {
  const row = thisMachineRow({})
  assert.equal(row.memory, null)
  assert.equal(row.percent, null)
  assert.equal(row.modelCount, 0)
  assert.deepEqual(row.actions, [])
})
