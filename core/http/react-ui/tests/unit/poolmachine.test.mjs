// A worker pool runs models on this machine too, so the totals count it.
import assert from 'node:assert/strict'
import test from 'node:test'
import { thisMachineNode } from '../../src/utils/thisMachineNode.js'
import { capacityOf } from '../../src/utils/operateStatus.js'

const GB = 1024 ** 3
const RESOURCES = { type: 'ram', gpus: [], ram: { total: 16 * GB, available: 4 * GB } }

test('worker pool: this machine is counted beside the workers', () => {
  const machine = thisMachineNode(RESOURCES, { loaded_models: [
    { id: 'here', process: { pid: 7 } },
    // A model on a worker is listed too, and has no process of this host.
    { id: 'there' },
  ] })
  assert.equal(machine.model_count, 1)
  const workers = [{ id: 'w1', status: 'healthy', total_ram: 32 * GB, available_ram: 24 * GB }]
  const pool = capacityOf({ resources: RESOURCES, nodes: [machine, ...workers], distributed: true })
  assert.equal(pool.nodes, 2)
  assert.equal(pool.total, 48 * GB)
  assert.equal(pool.used, 20 * GB)
})

test('worker pool: a host that cannot be read adds nothing', () => {
  assert.equal(thisMachineNode(null, null), null)
})
