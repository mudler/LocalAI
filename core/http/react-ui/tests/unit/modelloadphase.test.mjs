import test from 'node:test'
import assert from 'node:assert/strict'
import { loadPhaseView, LOAD_PHASES, loadStatusPollStart, loadStatusPollStep, loadStatusPollEnabled } from '../../src/utils/modelLoadPhase.js'

const now = Date.parse('2026-01-01T00:10:00Z')

test('modelloadphase: no status, a failed load or an unknown state draw nothing', () => {
  assert.equal(loadPhaseView(null, now), null)
  assert.equal(loadPhaseView('x', now), null)
  assert.equal(loadPhaseView({ state: 'failed' }, now), null)
  assert.equal(loadPhaseView({ state: 'warming' }, now), null)
})

test('modelloadphase: the phases are in load order', () => {
  assert.deepEqual(LOAD_PHASES, ['pending', 'installing', 'staging', 'loading'])
})

test('modelloadphase: staging shows the transfer and its bytes', () => {
  const v = loadPhaseView({ state: 'staging', node: 'worker-1', progress: 41.5, bytes_sent: 10, total_bytes: 40 }, now)
  assert.equal(v.phase, 'staging')
  assert.equal(v.node, 'worker-1')
  assert.equal(v.progress, 41.5)
  assert.equal(v.sent, 10)
  assert.equal(v.total, 40)
})

test('modelloadphase: loading shows the backend progress, or no bar when there is none', () => {
  // The staging percentage of a finished transfer is not load progress.
  const none = loadPhaseView({ state: 'loading', progress: 100, total_bytes: 40 }, now)
  assert.equal(none.progress, 0)
  assert.equal(none.total, 0)
  const some = loadPhaseView({ state: 'loading', progress: 100, load_progress: 63 }, now)
  assert.equal(some.progress, 63)
  assert.equal(loadPhaseView({ state: 'loading', load_progress: 140 }, now).progress, 100)
})

test('modelloadphase: budget of the phase', () => {
  const v = loadPhaseView({ state: 'loading', phase_started_at: '2026-01-01T00:08:00Z', phase_budget_seconds: 1700 }, now)
  assert.equal(v.budgetSeconds, 1700)
  assert.equal('elapsedSeconds' in v, false)
  assert.equal(loadPhaseView({ state: 'installing' }, now).budgetSeconds, null)
})

test('modelloadphase: only a distributed server is asked for load status', () => {
  // A server that is not distributed has no cold-load jobs: every poll
  // would be a 404, so the chat does not send one.
  assert.equal(loadStatusPollEnabled({ distributed: true }, true, false), true)
  assert.equal(loadStatusPollEnabled({ distributed: false }, true, false), false)
  assert.equal(loadStatusPollEnabled({}, true, false), false, 'features not read yet')
  assert.equal(loadStatusPollEnabled(null, true, false), false)
  assert.equal(loadStatusPollEnabled({ distributed: 'yes' }, true, false), false)
  assert.equal(loadStatusPollEnabled({ distributed: true }, false, false), false, 'no reply waits')
  assert.equal(loadStatusPollEnabled({ distributed: true }, true, true), false, 'the model is warm')
})

const notFound = Object.assign(new Error('HTTP 404'), { status: 404 })

test('modelloadphase: polling stops when the server keeps answering 404', () => {
  // A second guard: the chat polls only a distributed server, and a 404
  // there means no load runs.
  let s = loadStatusPollStart()
  assert.equal(s.stopped, false)
  s = loadStatusPollStep(s, { error: notFound })
  assert.equal(s.stopped, false, 'the load may not be claimed yet')
  s = loadStatusPollStep(s, { error: notFound })
  assert.equal(s.stopped, true)
})

test('modelloadphase: polling stops on the 404 after a load ended', () => {
  let s = loadStatusPollStep(loadStatusPollStart(), { status: { state: 'staging' } })
  assert.equal(s.stopped, false)
  s = loadStatusPollStep(s, { error: notFound })
  assert.equal(s.stopped, true)
})

test('modelloadphase: other failures do not stop polling', () => {
  let s = loadStatusPollStart()
  for (let i = 0; i < 5; i++) s = loadStatusPollStep(s, { error: Object.assign(new Error('HTTP 503'), { status: 503 }) })
  assert.equal(s.stopped, false)
  s = loadStatusPollStep(s, { error: new Error('network') })
  assert.equal(s.stopped, false)
})

test('modelloadphase: a new reply wait polls again', () => {
  let s = loadStatusPollStart()
  s = loadStatusPollStep(loadStatusPollStep(s, { error: notFound }), { error: notFound })
  assert.equal(s.stopped, true)
  assert.equal(loadStatusPollStart().stopped, false)
})

test('modelloadphase: the weights-read hint is passed through only when true', () => {
  assert.equal(loadPhaseView({ state: 'loading', weights_read: true }, now).weightsRead, true)
  assert.equal(loadPhaseView({ state: 'loading', weights_read: 'yes' }, now).weightsRead, false)
})
