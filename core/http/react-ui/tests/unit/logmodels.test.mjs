import test from 'node:test'
import assert from 'node:assert/strict'
import { buildLogModels, failedLoads, groupLogModels, MAX_STREAMS, pickCopy, shownCopies } from '../../src/utils/logModels.js'

const nodes = ['a', 'b', 'c'].map(id => ({ id, name: `gpu-${id}`, status: 'healthy' }))
const failed = (model, node_id) => ({ model, node_id, node_name: `gpu-${node_id}`, status: 'failed', error: 'x', ended_at: '2026-01-02T10:00:00Z' })
const states = m => Object.fromEntries(m.copies.map(c => [c.nodeId, c.state]))

test('a single server: failed, loaded, stopped and unknown', () => {
  const models = buildLogModels({
    localLogs: ['bad', 'run', 'old', 'quiet'],
    localLoaded: [{ id: 'run', backend: 'llama-cpp' }],
    outcomes: [
      { model: 'bad', status: 'failed', ended_at: '2026-01-02T10:00:00Z' },
      { model: 'run', status: 'loaded', ended_at: '2026-01-02T09:00:00Z' },
      { model: 'old', status: 'loaded', ended_at: '2026-01-02T08:00:00Z' },
    ],
  })
  assert.deepEqual(Object.fromEntries(models.map(m => [m.id, m.state])), { bad: 'failed', old: 'stopped', quiet: 'idle', run: 'loaded' })
  assert.deepEqual(groupLogModels(models).map(g => [g.id, g.models.map(m => m.id)]), [['failed', ['bad']], ['loaded', ['run']], ['stopped', ['old', 'quiet']]])
  assert.deepEqual(groupLogModels(models, 'RU').map(g => g.id), ['loaded'])
})

test('a load that failed before a process started is listed without a log', () => {
  const [m] = buildLogModels({ outcomes: [{ model: 'x', status: 'failed', backend: 'nope', ended_at: '2026-01-02T10:00:00Z' }] })
  assert.equal(m.state, 'failed')
  assert.equal(m.backend, 'nope')
  assert.equal(m.copies[0].hasLog, false)
})

test('a model on several workers counts what runs and what failed', () => {
  const [m] = buildLogModels({
    nodes,
    nodeModels: [
      { model_name: 'q', node_id: 'a', replica_index: 1, state: 'loaded' },
      { model_name: 'q', node_id: 'a', replica_index: 0, state: 'loaded' },
      { model_name: 'q', node_id: 'b', state: 'loaded' },
    ],
    nodeLogs: { c: ['q'] },
    outcomes: [failed('q', 'c')],
  })
  assert.deepEqual(states(m), { a: 'loaded', b: 'loaded', c: 'failed' })
  assert.deepEqual([m.loaded, m.failed, m.wanted], [2, 1, 3])
  assert.deepEqual(m.copies[0].replicas, [0, 1])
  assert.equal(groupLogModels([m])[0].id, 'loaded', 'it did start, on another worker')
})

test('a copy that runs is loaded, even when the record of a second replica says failed', () => {
  const [m] = buildLogModels({ nodes, nodeModels: [{ model_name: 'q', node_id: 'a', state: 'loaded' }], outcomes: [failed('q', 'a')] })
  assert.equal(m.state, 'loaded')
  assert.equal(m.copies[0].outcome.status, 'failed')
})

test('a worker that does not answer is marked', () => {
  const [m] = buildLogModels({ nodes: [{ id: 'a', name: 'gpu-a', status: 'offline' }], outcomes: [failed('q', 'a')] })
  assert.equal(m.copies[0].offline, true)
})

test('six workers are shown at most', () => {
  const few = Array.from({ length: 6 }, (_, i) => ({ nodeId: `n${i}`, state: 'loaded' }))
  const many = Array.from({ length: 9 }, (_, i) => ({ nodeId: `n${i}`, state: i === 4 || i === 7 ? 'failed' : 'loaded' }))
  assert.equal(shownCopies(few).length, 6)
  assert.deepEqual(shownCopies(few, ['n2']).map(c => c.nodeId), ['n2'])
  assert.deepEqual(shownCopies(few, ['gone']).length, 6, 'a worker that left does not empty the view')
  assert.deepEqual(shownCopies(many).map(c => c.nodeId), ['n4', 'n7'])
  assert.equal(shownCopies(many, many.map(c => c.nodeId)).length, MAX_STREAMS)
  assert.equal(shownCopies(many.map(c => ({ ...c, state: 'loaded' }))).length, 1)

  assert.deepEqual(pickCopy(few, few, 'n3'), ['n3'])
  assert.deepEqual(pickCopy(many, shownCopies(many), 'n1'), ['n4', 'n7', 'n1'])
  assert.deepEqual(pickCopy(many, shownCopies(many), 'n4'), ['n7'])
  assert.deepEqual(pickCopy(many, [many[0]], 'n0'), ['n0'], 'the last one stays')
  assert.equal(pickCopy(many, many.slice(0, 6), 'n8').length, 6)
})

test('what needs a person: one entry for each model, without the dismissed ones', () => {
  const list = failedLoads(
    [failed('q', 'a'), failed('q', 'b'), { ...failed('r', 'a'), dismissed: true }, { ...failed('s', 'a'), status: 'loaded' }],
    [{ model_name: 'q', node_id: 'c' }, { model_name: 'q', node_id: 'c', replica_index: 1 }],
  )
  assert.deepEqual(list.map(l => [l.model, l.outcomes.length, l.wanted]), [['q', 2, 3]])
  assert.deepEqual(failedLoads([{ model: 'x', status: 'failed' }])[0].wanted, 1)
})
