// The kept previous versions on the History tab: which entry offers a roll
// back, and what is said of the ones that cannot be used.
import test from 'node:test'
import assert from 'node:assert/strict'
import { nodesLeft, reasonKey, rollbackOf, rollbacksByChange } from '../../src/utils/previousVersions.js'
import { historyEntries } from '../../src/utils/changes.js'
import { backendRows, badgeOf } from '../../src/utils/updates.js'
import { canRetryOp, recentTitle, verbOf } from '../../src/utils/opsActivity.js'

const kept = (extra = {}) => ({ kind: 'backend', name: 'llama-cpp', change_id: 'j1', available: true, ...extra })
const item = (extra = {}) => ({ kind: 'backend', name: 'llama-cpp', source: { jobID: 'j1' }, ...extra })

test('only a version the server can go back to now gives a button', () => {
  assert.equal(rollbacksByChange([kept()]).size, 1)
  assert.equal(rollbacksByChange([kept({ available: false, reason: 'files_missing' })]).size, 0)
  assert.equal(rollbacksByChange([kept({ change_id: '' })]).size, 0, 'nothing says which change replaced it')
  assert.equal(rollbacksByChange(undefined).size, 0)
})

test('the button is on the change that replaced the version, in a run too', () => {
  const by = rollbacksByChange([kept(), kept({ kind: 'model', name: 'tiny', change_id: 'j2' })])
  assert.equal(rollbackOf(item(), by).name, 'llama-cpp')
  assert.equal(rollbackOf(item({ source: { job_id: 'j1', name: 'official/llama-cpp' }, name: 'Llama' }), by).name, 'llama-cpp', 'a library backend carries its source')
  assert.equal(rollbackOf(item({ source: { jobID: 'j0' } }), by), null, 'an older update of the same backend')
  assert.equal(rollbackOf(item({ kind: 'model' }), by), null)
  assert.equal(rollbackOf(item({ name: 'whisper' }), by), null)
  assert.equal(rollbackOf(item({ source: {} }), by), null)
  assert.equal(rollbackOf(item(), undefined), null)
})

test('the nodes that stay as they are, by the reason', () => {
  const nodes = [{ node_name: 'a', state: 'ready' }, { node_name: 'b', state: 'older_worker' }, { node_id: 'c', state: 'unreachable' }, { node_name: 'd', state: 'older_worker' }]
  assert.deepEqual(nodesLeft({ nodes }), [{ state: 'older_worker', names: ['b', 'd'] }, { state: 'unreachable', names: ['c'] }])
  assert.deepEqual(nodesLeft({}), [])
  assert.equal(reasonKey('busy'), 'busy')
  assert.equal(reasonKey('something-new'), 'other')
})

test('a roll back is a change of its own, and is not offered as a retry', () => {
  const rec = { jobID: 'r1', name: 'llama-cpp', isBackend: true, taskType: 'rollback', outcome: 'failed', finishedAt: '2026-10-08T11:01:00Z' }
  const [entry] = historyEntries({ records: [rec] })
  assert.equal(entry.items[0].action, 'rollback')
  assert.equal(entry.items[0].retryable, false)
  assert.equal(canRetryOp({ ...rec, error: 'no driver' }), false)
  assert.equal(verbOf(rec), 'rollingBack')
  assert.equal(recentTitle(rec, k => k), 'inbox.ops.recent.rolledBack')
})

test('a held backend is listed, and does not ask for a person', () => {
  const snapshot = { items: [{ id: 'gallery:b', kind: 'gallery', name: 'b', installedVersion: '1', availableVersion: '2', held: true }], sources: {} }
  const rows = backendRows(snapshot, { auto: false })
  assert.equal(rows[0].onHold, true)
  assert.equal(rows[0].state, 'ready', 'a person can still update it')
  assert.equal(badgeOf(rows).count, 0)
  assert.equal(backendRows(snapshot, { operations: [{ name: 'b', taskType: 'rollback', error: 'no driver' }] })[0].state, 'ready', 'a failed roll back is not a failed update')
})
