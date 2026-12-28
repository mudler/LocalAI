import test from 'node:test'
import assert from 'node:assert/strict'
import { crashesNeedingYou, crashOfLoad, endingOf, runEvents } from '../../src/utils/backendRuns.js'
import { buildLogModels, groupLogModels } from '../../src/utils/logModels.js'
import { buildRows, prepareLine } from '../../src/utils/logLines.js'

const at = s => new Date(Date.UTC(2026, 0, 2, 10, 0, s)).toISOString()
const run = (id, status, from, to, more = {}) => ({ id, process: 'm', model: 'm', status, started_at: at(from), ...(to !== null && { ended_at: at(to) }), ...more })
const line = (s, text, id) => prepareLine({ timestamp: at(s), stream: 'stderr', text, run: id }, s + 1, 'server')
const shape = rows => rows.map(r => (r.type === 'event' ? `${r.event.earlier ? 'earlier ' : ''}${r.event.kind}:${r.event.run.id}` : r.line.text))

test('an ending says only what the record says', () => {
  const key = r => endingOf(r).key
  assert.equal(key({ status: 'crashed', exit_code: 139 }), 'crashedCode')
  assert.equal(key({ status: 'crashed', exit_code: 0 }), 'crashedCode')
  assert.equal(key({ status: 'crashed', signaled: true, signal: 'SIGKILL' }), 'crashedSignalName')
  assert.equal(key({ status: 'crashed', signaled: true }), 'crashedSignal')
  assert.equal(key({ status: 'crashed' }), 'crashed')
  assert.equal(key({ status: 'stopped', stop_reason: 'idle' }), 'stopped.idle')
  assert.equal(key({ status: 'stopped', stop_reason: 'from-the-future' }), 'stopped.other')
  assert.equal(key({ status: 'exited', exit_code: 0 }), 'exited')
  assert.equal(key({ status: 'something new' }), 'unknown')
})

test('starts and ends stand around the lines of their process', () => {
  const lines = [line(2, 'one', 'a'), line(4, 'last words', 'a'), line(12, 'two', 'b')]
  // The end of "a" was seen before its last line was read.
  const events = runEvents([run('b', 'running', 10, null), run('a', 'crashed', 1, 3)], { server: lines })
  const { rows } = buildRows(lines, { events, today: '' })
  assert.deepEqual(shape(rows.filter(r => r.type !== 'day')), ['earlier start:a', 'one', 'last words', 'earlier end:a', 'start:b', 'two'])
})

test('a process that printed nothing is told by its record, an older one is not', () => {
  const runs = [run('b', 'crashed', 10, 11), run('a', 'crashed', 1, 2)]
  assert.deepEqual(runEvents(runs, { server: [] }).map(e => e.key), ['sb', 'eb'])
  assert.deepEqual(runEvents(runs, { other: [] }), [])
})

test('a narrowed list keeps the crashes only', () => {
  const lines = [line(2, 'E bad error', 'a')]
  const events = runEvents([run('a', 'crashed', 1, 3)], { server: lines })
  const kinds = options => buildRows(lines, { events, today: '', ...options }).rows.filter(r => r.type === 'event').map(r => r.event.kind)
  assert.deepEqual(kinds({ level: 'errors' }), ['end'])
  assert.deepEqual(kinds({ query: 'bad', onlyMatches: true }), [])
})

test('a fold never joins two processes', () => {
  const lines = [line(1, 'tick 1', 'a'), line(2, 'tick 2', 'a'), line(3, 'tick 3', 'b'), line(4, 'tick 4', 'b')]
  assert.equal(buildRows(lines, { today: '' }).rows.filter(r => r.type === 'fold').length, 0)
})

test('the state of a copy follows its last process', () => {
  const state = (runs, more) => buildLogModels({ localLogs: ['m'], runs: { runs }, ...more })[0].state
  assert.equal(state([run('a', 'crashed', 1, 2)]), 'crashed')
  assert.equal(state([run('a', 'crashed', 1, 2)], { localLoaded: [{ id: 'm' }] }), 'crashed', 'the server did not see yet that it is gone')
  assert.equal(state([run('b', 'running', 3, null), run('a', 'crashed', 1, 2)], { localLoaded: [{ id: 'm' }] }), 'loaded')
  assert.equal(state([run('b', 'stopped', 3, 4), run('a', 'crashed', 1, 2)]), 'stopped')
  assert.equal(state([run('a', 'unknown', 1, null)]), 'idle')
  assert.equal(state([run('a', 'unknown', 1, null, { node_id: 'n1' })], { localLogs: [], nodes: [{ id: 'n1', name: 'w1', status: 'unhealthy' }] }), 'offline', 'its worker does not answer')
  const row = updated_at => ({ nodes: [{ id: 'n1', name: 'w1', status: 'healthy' }], nodeModels: [{ model_name: 'm', node_id: 'n1', updated_at }] })
  const onWorker = { node_id: 'n1', ended_at: '2026-01-01T10:00:00Z' }
  assert.equal(state([run('a', 'crashed', 1, 2, onWorker)], row('2026-01-01T09:00:00Z')), 'crashed', 'the crash is newer than the row')
  assert.equal(state([run('a', 'crashed', 1, 2, onWorker)], row('2026-01-01T11:00:00Z')), 'loaded', 'it was loaded again')
  assert.equal(state([run('a', 'crashed', 1, 2, onWorker)], row(undefined)), 'loaded', 'the time of the row is not known')
  assert.equal(state([run('a', 'running', 1, null)]), 'idle', 'the process runs, the model is not loaded')
  assert.equal(state([run('a', 'stopped', 1, 2, { stop_reason: 'failed_load' })]), 'failed', 'known after a restart too')
  const failed = { model: 'm', status: 'failed', started_at: at(0), ended_at: at(3) }
  assert.equal(state([run('a', 'crashed', 1, 2)], { outcomes: [failed] }), 'failed')
  assert.equal(state([run('b', 'crashed', 5, 6)], { outcomes: [failed] }), 'crashed')
})

test('a worker that reports nothing changes nothing', () => {
  const [m] = buildLogModels({ nodes: [{ id: 'n', name: 'w', status: 'healthy' }], nodeLogs: { n: ['m'] }, runs: { runs: [], workers: [{ node_id: 'n', node_name: 'w', current: false }] } })
  assert.equal(m.state, 'idle')
  assert.equal(m.copies[0].reportedAt, null)
})

test('a crashed model has a group, and one that was deleted has no entry', () => {
  const models = buildLogModels({ runs: { runs: [run('a', 'crashed', 1, 2), { ...run('b', 'crashed', 1, 2), model: 'gone', model_removed: true }] } })
  assert.deepEqual(groupLogModels(models).map(g => [g.id, g.models.map(m => m.id)]), [['crashed', ['m']]])
})

test('a log read before the worker went away is listed', () => {
  const [m] = buildLogModels({ nodes: [{ id: 'n', name: 'w', status: 'offline' }], runs: { runs: [], workers: [{ node_id: 'n', node_name: 'w', last_logs: { m: at(1) } }] } })
  assert.equal(m.copies[0].offline, true)
  assert.equal(m.copies[0].hasLog, true)
})

const now = Date.parse(at(30))
const needs = (runs, outcomes) => crashesNeedingYou(runs, outcomes, now).map(c => [c.model, c.crashes.length, c.repeated, c.down])

test('a crash needs a person while nothing runs in its place', () => {
  assert.deepEqual(needs([run('a', 'crashed', 1, 2)]), [['m', 1, 0, true]])
  assert.deepEqual(needs([run('a', 'crashed', 1, 2, { dismissed: true })]), [])
  assert.deepEqual(needs([run('a', 'crashed', 1, 2, { model_removed: true })]), [])
  assert.deepEqual(needs([run('b', 'running', 3, null), run('a', 'crashed', 1, 2)]), [])
  assert.deepEqual(needs([run('b', 'stopped', 3, 4), run('a', 'crashed', 1, 2)]), [])
  assert.deepEqual(needs([run('a', 'crashed', 4, 5), run('b', 'running', 1, null, { process: 'm#1', node_id: 'n' })]), [], 'another worker runs it')
  assert.deepEqual(needs([run('a', 'stopped', 1, 2), run('b', 'exited', 1, 2, { model: 'x' }), run('c', 'unknown', 1, null, { model: 'y' })]), [])
})

test('repeated crashes need a person although the model runs', () => {
  const runs = [run('d', 'running', 9, null), run('c', 'crashed', 5, 6), run('b', 'crashed', 3, 4), run('a', 'crashed', 1, 2)]
  assert.deepEqual(needs(runs), [['m', 3, 3, false]])
  assert.deepEqual(crashesNeedingYou(runs, [], now + 3 * 3_600_000), [])
})

test('a crash that ended a load is told by the failed load', () => {
  const failed = { model: 'm', status: 'failed', started_at: at(0), ended_at: at(3) }
  const crash = run('a', 'crashed', 1, 2)
  assert.deepEqual(needs([crash], [failed]), [])
  assert.deepEqual(needs([crash], [{ ...failed, dismissed: true }]), [], 'dismissed with its load')
  assert.equal(crashOfLoad([crash], failed), crash)
  assert.equal(crashOfLoad([{ ...crash, node_id: 'n' }], failed), null)
  assert.equal(crashOfLoad([run('z', 'crashed', 40, 50)], failed), null)
})
