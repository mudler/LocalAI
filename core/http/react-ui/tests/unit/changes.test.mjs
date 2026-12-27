// The model of the Changes page: what happened, from the update runs and the
// records of single operations, and what the address of the page asks for.
import test from 'node:test'
import assert from 'node:assert/strict'
import { countOutcomes, filterEntries, groupByDay, historyEntries, outsideRun, runsNeedingYou, secondsBetween, summaryOf, tabOf, worstOutcome } from '../../src/utils/changes.js'

const run = (extra = {}) => ({
  id: 'r1', state: 'finished', source: 'manual', actor: 'u1', created_at: '2026-10-08T10:00:00Z', finished_at: '2026-10-08T10:04:00Z',
  items: [
    { key: 'a', kind: 'gallery', name: 'llama-cpp', from: '1', to: '2', phase: 'updated', job_id: 'j1' },
    { key: 'b', kind: 'addon', name: 'notes', title: 'Notes', from: '1', to: '2', phase: 'rolled_back', job_id: 'j2' },
  ],
  ...extra,
})
const record = (jobID, extra = {}) => ({ jobID, name: jobID, outcome: 'completed', startedAt: '2026-10-08T11:00:00Z', finishedAt: '2026-10-08T11:01:00Z', ...extra })

test('one list, newest first; a job of a run is not listed twice', () => {
  const entries = historyEntries({ runs: [run()], records: [record('m1'), record('j1', { isBackend: true }), record('m1')], userNames: new Map([['u1', 'Ada']]) })
  assert.deepEqual(entries.map(e => e.id), ['job:m1', 'run:r1'])
  assert.deepEqual(entries[1].who, { kind: 'person', name: 'Ada' })
  assert.equal(entries[1].seconds, 240)
  assert.deepEqual(entries[1].items.map(i => [i.kind, i.name, i.from, i.outcome]), [['backend', 'llama-cpp', '1', 'done'], ['addon', 'Notes', '1', 'rolled_back']])
})

test('user and versions are optional: an old record says nothing of them', () => {
  const [plain] = historyEntries({ records: [record('m1')] })
  assert.equal(plain.who, null)
  assert.equal(plain.items[0].from, '')
  assert.equal(plain.items[0].to, '')
  assert.equal(historyEntries({ runs: [run({ actor: 'gone' })] })[0].who.name, '', 'an unknown person has no name')
  assert.deepEqual(historyEntries({ runs: [run({ source: 'auto', actor: '' })] })[0].who, { kind: 'auto', name: '' })
})

test('a record tells who asked, by which way, and the versions', () => {
  const userNames = new Map([['u1', 'Ada']])
  const who = extra => historyEntries({ records: [record('m1', extra)], userNames })[0].who
  assert.deepEqual(who({ source: 'person', userID: 'u1' }), { kind: 'person', name: 'Ada' })
  assert.deepEqual(who({ source: 'assistant', userID: 'u1' }), { kind: 'assistant', name: 'Ada' })
  assert.deepEqual(who({ source: 'api_key' }), { kind: 'api_key', name: '' })
  assert.deepEqual(who({ source: 'addon', userID: 'notes' }), { kind: 'addon', name: 'notes' })
  assert.equal(who({ source: 'something-new' }), null)
  const [entry] = historyEntries({ records: [record('m1', { fromVersion: '1.0', toVersion: 'sha256:' + 'ab'.repeat(32) })] })
  assert.deepEqual([entry.items[0].from, entry.items[0].to], ['1.0', 'abababababab'])
  const runWho = extra => historyEntries({ runs: [run(extra)], userNames })[0].who
  assert.deepEqual(runWho({ source: 'assistant' }), { kind: 'assistant', name: 'Ada' })
  assert.deepEqual(runWho({ actor: 'addon:notes' }), { kind: 'addon', name: 'notes' })
})

test('what another list shows is not told twice, and an install that was paused has no duration', () => {
  const records = [record('m1', { inRun: true }), record('m2', { outcome: 'failed' }), record('m3', { wasPaused: true })]
  const entries = historyEntries({ records, operations: [{ jobID: 'm2', error: 'no space' }] })
  assert.deepEqual(entries.map(e => [e.id, e.seconds]), [['job:m3', null]])
})

test('a run that still runs, or has no items, is not history', () => {
  assert.deepEqual(historyEntries({ runs: [run({ state: 'running' }), run({ id: 'r2', items: [] })] }), [])
})

test('a duration is not made up from a wrong start', () => {
  assert.equal(secondsBetween('0001-01-01T00:00:00Z', '2026-10-08T10:00:00Z'), null)
  assert.equal(secondsBetween('2026-10-08T10:00:01Z', '2026-10-08T10:00:00Z'), null)
  assert.equal(secondsBetween('', '2026-10-08T10:00:00Z'), null)
})

test('retry is offered only for what can be asked again, and only on the newest record of it', () => {
  const failed = (id, at, extra) => record(id, { name: 'x', outcome: 'failed', finishedAt: at, ...extra })
  const retry = records => historyEntries({ records }).map(e => e.items[0].retryable)
  assert.deepEqual(retry([failed('1', '2026-10-08T11:00:00Z'), failed('2', '2026-10-08T12:00:00Z')]), [true, false])
  assert.deepEqual(retry([failed('1', '2026-10-08T11:00:00Z', { isDeletion: true })]), [false])
  assert.deepEqual(retry([failed('1', '2026-10-08T11:00:00Z', { isAddon: true })]), [false])
  assert.deepEqual(retry([failed('1', '2026-10-08T11:00:00Z', { taskType: 'staging' })]), [false])
  assert.deepEqual(retry([failed('1', '2026-10-08T11:00:00Z', { imported: true })]), [false])
})

test('filters leave the matching items of a run and nothing whose maker is unknown', () => {
  const entries = historyEntries({ runs: [run()], records: [record('m1')] })
  assert.deepEqual(filterEntries(entries, { kind: 'addon' }).map(e => e.items.map(i => i.name)), [['Notes']])
  assert.deepEqual(filterEntries(entries, { problems: true }).map(e => e.id), ['run:r1'])
  assert.deepEqual(filterEntries(entries, { who: 'person' }).map(e => e.id), ['run:r1'])
  assert.deepEqual(filterEntries(entries, { who: 'auto' }), [])
  const asked = historyEntries({ records: [record('m1', { source: 'assistant' }), record('m2', { source: 'person' })] })
  assert.deepEqual(filterEntries(asked, { who: 'assistant' }).map(e => e.id), ['job:m1'])
})

test('days are local, the summary counts items of the last seven days', () => {
  const now = new Date(2026, 9, 8, 12).getTime()
  const at = (days, hour) => new Date(2026, 9, 8 - days, hour).toISOString()
  const entries = historyEntries({ records: [record('a', { finishedAt: at(0, 1) }), record('b', { finishedAt: at(0, 0) }), record('c', { finishedAt: at(1, 23), outcome: 'failed' }), record('d', { finishedAt: at(9, 1) })] })
  assert.deepEqual(groupByDay(entries, now).map(d => [d.ago, d.entries.length]), [[0, 2], [1, 1], [9, 1]])
  const sum = summaryOf(entries, now)
  assert.deepEqual([sum.total, sum.done, sum.failed], [3, 2, 1])
})

test('a run shows its most serious outcome', () => {
  assert.equal(worstOutcome([{ outcome: 'done' }, { outcome: 'rolled_back' }, { outcome: 'failed' }]), 'failed')
  assert.equal(worstOutcome([{ outcome: 'done' }, { outcome: 'cancelled' }]), 'done')
  assert.equal(worstOutcome([{ outcome: 'cancelled' }]), 'cancelled')
  assert.equal(countOutcomes([{ outcome: 'done' }]).done, 1)
})

test('a run waits for a person until it is dismissed or every problem is replaced', () => {
  assert.deepEqual(runsNeedingYou([run()]).map(e => e.items.map(i => i.key)), [['b']])
  assert.deepEqual(runsNeedingYou([run({ dismissed: true })]), [])
  assert.deepEqual(runsNeedingYou([run({ state: 'running' })]), [])
  assert.deepEqual(runsNeedingYou([run({ items: [{ key: 'b', kind: 'addon', phase: 'failed', resolved: true }] })]), [])
})

test('the address decides the tab; a run without a tab opens where it is', () => {
  const tab = (q, r) => tabOf(new URLSearchParams(q), r)
  assert.equal(tab(''), 'available')
  assert.equal(tab('tab=nonsense'), 'available')
  assert.equal(tab('filter=ready'), 'available')
  assert.equal(tab('filter=updating'), 'running')
  assert.equal(tab('tab=history&filter=updating'), 'history')
  assert.equal(tab('run=r1', { state: 'running' }), 'running')
  assert.equal(tab('run=r1', { state: 'finished' }), 'history')
  assert.equal(tab('run=gone', null), 'history')
})

test('an operation of a run that goes on is not listed beside it, also before its item has a job', () => {
  const going = run({ state: 'running', items: [{ key: 'a', kind: 'gallery', name: 'llama-cpp', phase: 'starting' }, { key: 'b', kind: 'gallery', name: 'whisper', phase: 'updating', job_id: 'j2' }] })
  const ops = [{ jobID: 'x', name: 'llama-cpp', isBackend: true }, { jobID: 'j2', name: 'whisper', isBackend: true }, { jobID: 'y', name: 'llama-cpp' }]
  assert.deepEqual(outsideRun(ops, going).map(op => op.jobID), ['y'], 'a model of the same name is other work')
  assert.equal(outsideRun(ops, null), ops)
})
