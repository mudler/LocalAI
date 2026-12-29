// A single install accepts workers by default, so /api/nodes answers it too.
// Until a worker joins, the admin pages must treat it as one machine and keep
// the readings of the host.
import { mount, closeAll, React, act } from './domharness.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'
import { jsxServer } from './ssrjsx.mjs'

const POOL = { distributed: false, worker_pool: true }
const CLUSTER = { distributed: true, worker_pool: false }

let server
let useDistributedMode
let nodes = []
let features = POOL

test.before(async () => {
  globalThis.__poolNodes = async () => nodes
  globalThis.fetch = async () => ({ ok: true, json: async () => features })
  server = await jsxServer({
    '../utils/api': 'export const nodesApi = { list: () => globalThis.__poolNodes() }',
    '../utils/basePath': 'export const apiUrl = path => path',
  });
  ({ useDistributedMode } = await server.ssrLoadModule('/src/hooks/useDistributedMode.js'))
})
test.afterEach(closeAll)
test.after(async () => { await server.close() })

async function probe() {
  const seen = {}
  function Probe() {
    Object.assign(seen, useDistributedMode())
    return null
  }
  await mount(React.createElement(Probe))
  return seen
}

test('worker pool: with no worker the install is one machine, and a worker that joins makes it a cluster', async () => {
  features = POOL
  nodes = []
  const seen = await probe()
  assert.equal(seen.enabled, false)
  assert.equal(seen.pool, true)

  nodes = [{ id: 'w1', status: 'healthy' }]
  await act(async () => { await seen.refetch() })
  assert.equal(seen.enabled, true)
  assert.equal(seen.pool, false)
  assert.equal(seen.shared, true)
})

test('worker pool: a distributed frontend with no worker stays a cluster', async () => {
  features = CLUSTER
  nodes = []
  const seen = await probe()
  assert.equal(seen.enabled, true)
  assert.equal(seen.pool, false)
  assert.equal(seen.shared, false)

  nodes = [{ id: 'w1', status: 'healthy' }]
  await act(async () => { await seen.refetch() })
  assert.equal(seen.shared, false)
})
