import assert from 'node:assert/strict'
import test from 'node:test'

import { combinedMemoriesOf, memoryOf, splitCapacitiesOf } from '../../src/utils/swarm.js'

const GB = 1024 ** 3
const node = (extra = {}) => ({
  id: 'gpu-1', name: 'gpu-1', node_type: 'backend', status: 'healthy',
  total_vram: 48 * GB, available_vram: 20 * GB, ...extra,
})

test('combines each engine separately with the node local capacity', () => {
  const n = node({
    split_capacity: [
      {
        engine: 'llama', workers: 2, memory_bytes: 24 * GB,
        local_total_bytes: 48 * GB, local_available_bytes: 20 * GB,
        combined_total_bytes: 72 * GB, combined_available_bytes: 44 * GB,
      },
      {
        engine: 'mlx', workers: 1, memory_bytes: 96 * GB,
        local_total_bytes: 48 * GB, local_available_bytes: 20 * GB,
        combined_total_bytes: 144 * GB, combined_available_bytes: 116 * GB,
      },
    ],
  })

  assert.equal(memoryOf(n).total, 48 * GB, 'local memory stays local')
  assert.deepEqual(splitCapacitiesOf(n).map(c => [c.engine, c.workers, c.memory]), [
    ['llama', 2, 24 * GB],
    ['mlx', 1, 96 * GB],
  ])
  const combined = combinedMemoriesOf(n)
  assert.equal(combined.length, 2)
  assert.equal(combined[0].engine, 'llama')
  assert.equal(combined[0].total, 72 * GB)
  assert.equal(combined[0].used, 28 * GB)
  assert.equal(combined[0].available, 44 * GB)
  assert.equal(combined[1].engine, 'mlx')
  assert.equal(combined[1].total, 144 * GB)
  assert.equal(combined[1].used, 28 * GB)
})

test('derives the combined reading from split_capacity when the controller sends only worker bytes', () => {
  const n = node({
    total_vram: 16 * GB, available_vram: 8 * GB, vram_budget_bytes: 12 * GB,
    split_capacity: [{ engine: 'llama', workers: 1, memory_bytes: 24 * GB }],
  })
  const [combined] = combinedMemoriesOf(n)
  assert.equal(combined.localTotal, 12 * GB)
  assert.equal(combined.localAvailable, 8 * GB)
  assert.equal(combined.total, 36 * GB)
  assert.equal(combined.available, 32 * GB)
  assert.equal(combined.used, 4 * GB)
})

test('reports combined capacity for a CPU node from system memory', () => {
  const n = {
    id: 'cpu-1', node_type: 'backend', status: 'healthy',
    total_ram: 32 * GB, available_ram: 20 * GB,
    split_capacity: [{ engine: 'llama', workers: 1, memory_bytes: 16 * GB }],
  }
  const [combined] = combinedMemoriesOf(n)
  assert.equal(combined.total, 48 * GB)
  assert.equal(combined.available, 36 * GB)
  assert.equal(combined.used, 12 * GB)
})

test('ignores malformed, empty and duplicate split capacity entries', () => {
  const n = node({
    split_capacity: [
      null,
      {},
      { engine: '', memory_bytes: 8 * GB },
      { engine: 'llama', workers: 1, memory_bytes: 0 },
      { engine: 'llama', workers: 2, memory_bytes: 8 * GB },
      { engine: 'llama', workers: 1, memory_bytes: 16 * GB },
      { engine: 'mlx', workers: 'many', memory_bytes: 0 },
    ],
  })
  assert.deepEqual(splitCapacitiesOf(n), [{
    engine: 'llama', workers: 2, memory: 8 * GB,
    localTotal: null, localAvailable: null, combinedTotal: null, combinedAvailable: null,
  }])
  const combined = combinedMemoriesOf(n)
  assert.equal(combined.length, 1)
  assert.equal(combined[0].total, 56 * GB)
  assert.deepEqual(combinedMemoriesOf(node()), [])
})
