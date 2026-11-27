import test from 'node:test'
import assert from 'node:assert/strict'
import { loadPhaseView, LOAD_PHASES } from '../../src/utils/modelLoadPhase.js'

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

test('modelloadphase: elapsed time and budget of the phase', () => {
  const v = loadPhaseView({ state: 'loading', phase_started_at: '2026-01-01T00:08:00Z', phase_budget_seconds: 1700 }, now)
  assert.equal(v.elapsedSeconds, 120)
  assert.equal(v.budgetSeconds, 1700)
  const bare = loadPhaseView({ state: 'installing' }, now)
  assert.equal(bare.elapsedSeconds, null)
  assert.equal(bare.budgetSeconds, null)
})

test('modelloadphase: the weights-read hint is passed through only when true', () => {
  assert.equal(loadPhaseView({ state: 'loading', weights_read: true }, now).weightsRead, true)
  assert.equal(loadPhaseView({ state: 'loading', weights_read: 'yes' }, now).weightsRead, false)
})
