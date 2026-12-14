import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { waitingRows, watchWaiting, announceProposalWaiting, waitingOff, WAITING_POLL_MS, WAITING_PATH } from '../../src/utils/waitingChanges.js'
import { PROPOSAL_SETTLED } from '../../src/utils/proposalSettled.js'

const now = Date.parse('2026-12-02T12:00:00Z')
const p = (extra = {}) => ({ id: 'p1', addonId: 'nfon', state: 'pending', digest: 'sha256:1', expiresAt: '2026-12-02T12:04:00Z', ...extra })

test('waiting changes: only a pending change that can still be decided is listed', () => {
  assert.deepEqual(waitingRows({ proposals: [p()] }, now).map(x => x.id), ['p1'])
  assert.deepEqual(waitingRows({ proposals: [
    p({ id: 'expired', expiresAt: '2026-12-02T11:59:00Z' }),
    p({ id: 'applied', state: 'applied' }),
    p({ id: 'blocked', blocked: true }),
    p({ id: 'no-digest', digest: '' }),
    p({ id: '../confirm' }),
    p({ id: 'no-addon', addonId: '' }),
    null,
  ] }, now), [])
  assert.deepEqual(waitingRows(undefined, now), [])
  assert.deepEqual(waitingRows([p()], now), [], 'the route answers {proposals: [...]}, never a bare list')
})

// The answer of the real route, written by the server test
// (core/http/endpoints/addons/proposals_test.go, UPDATE_FIXTURES=1): a
// waiting change the route lists must be a row here.
test('waiting changes: the answer of GET /api/addons/proposals?state=pending is listed', () => {
  const answer = JSON.parse(readFileSync(new URL('./fixtures/pending-proposals.json', import.meta.url), 'utf8'))
  const first = answer.proposals[0]
  const rows = waitingRows(answer, Date.parse(first.createdAt))
  assert.deepEqual(rows.map(x => x.id), answer.proposals.map(x => x.id))
  assert.equal(rows[0].addonId, first.addonId)
})

// The list of waiting add-on changes is kept fresh by the rules of the change
// proposals of the chats (usePendingChanges): these drive the real watcher with
// a fake tab, fake timers and the real answer of the route.
const fixture = () => JSON.parse(readFileSync(new URL('./fixtures/pending-proposals.json', import.meta.url), 'utf8'))

function harness({ answers }) {
  const win = new EventTarget()
  const doc = new EventTarget()
  doc.visibilityState = 'visible'
  const intervals = []
  const timeouts = []
  const timers = {
    setInterval: (fn, ms) => { intervals.push({ fn, ms, on: true }); return intervals.length - 1 },
    clearInterval: (i) => { if (intervals[i]) intervals[i].on = false },
    setTimeout: (fn, ms) => { timeouts.push({ fn, ms, on: true }); return timeouts.length - 1 },
    clearTimeout: (i) => { if (timeouts[i]) timeouts[i].on = false },
  }
  const reads = []
  const seen = []
  let clock = Date.parse(fixture().proposals[0].createdAt)
  const read = (opts) => {
    reads.push(opts)
    const next = answers.length > 1 ? answers.shift() : answers[0]
    return typeof next === 'function' ? next() : Promise.resolve(next)
  }
  const settle = () => new Promise(r => setTimeout(r, 0))
  return { win, doc, timers, intervals, timeouts, reads, seen, read, settle, now: () => clock, tick: (ms) => { clock += ms } }
}

const start = (h, extra = {}) => watchWaiting({ read: h.read, onRows: rows => h.seen.push(rows.map(p => p.id)), win: h.win, doc: h.doc, timers: h.timers, now: h.now, ...extra })

test('waiting changes: read at once, again when the tab is shown, every minute and when a change is decided', async () => {
  const h = harness({ answers: [{ proposals: [] }, fixture()] })
  const w = start(h)
  await h.settle()
  assert.equal(h.reads.length, 1)
  assert.deepEqual(h.seen.at(-1), [])
  // The tab comes back: the change that appeared meanwhile is listed.
  h.doc.dispatchEvent(new Event('visibilitychange'))
  await h.settle()
  assert.equal(h.reads.length, 2)
  assert.deepEqual(h.seen.at(-1), ['mine-1'])
  // A hidden tab is not a reason to read (counter-check).
  h.doc.visibilityState = 'hidden'
  h.doc.dispatchEvent(new Event('visibilitychange'))
  await h.settle()
  assert.equal(h.reads.length, 2)
  // Every minute, the same as usePendingChanges.
  assert.equal(h.intervals[0].ms, WAITING_POLL_MS)
  assert.equal(WAITING_POLL_MS, 60_000)
  h.intervals[0].fn()
  await h.settle()
  assert.equal(h.reads.length, 3)
  // A decided change reads the list again.
  h.win.dispatchEvent(new CustomEvent(PROPOSAL_SETTLED, { detail: { id: 'mine-1', state: 'applied' } }))
  await h.settle()
  assert.equal(h.reads.length, 4)
  w.stop()
  h.win.dispatchEvent(new CustomEvent(PROPOSAL_SETTLED, { detail: { id: 'mine-1', state: 'applied' } }))
  await h.settle()
  assert.equal(h.reads.length, 4, 'a stopped watcher reads nothing')
  assert.equal(h.intervals[0].on, false)
})

test('waiting changes: a held change a chat drew reads the list unless it is known', async () => {
  const h = harness({ answers: [{ proposals: [] }, fixture()] })
  start(h)
  await h.settle()
  announceProposalWaiting('mine-1', h.win)
  await h.settle()
  assert.equal(h.reads.length, 2)
  assert.deepEqual(h.seen.at(-1), ['mine-1'])
  // Known now: the same announcement (the row of the list itself) reads nothing.
  announceProposalWaiting('mine-1', h.win)
  await h.settle()
  assert.equal(h.reads.length, 2)
  announceProposalWaiting('../confirm', h.win)
  await h.settle()
  assert.equal(h.reads.length, 2, 'an id that is no proposal id is not announced')
})

test('waiting changes: a row leaves when its five minutes are over, without a read', async () => {
  const h = harness({ answers: [fixture()] })
  start(h)
  await h.settle()
  assert.deepEqual(h.seen.at(-1), ['mine-1'])
  const p = fixture().proposals[0]
  const timer = h.timeouts.find(x => x.on)
  assert.ok(timer, 'a timer waits for the expiry')
  assert.ok(Math.abs(timer.ms - (Date.parse(p.expiresAt) - Date.parse(p.createdAt))) < 1000)
  h.tick(timer.ms)
  timer.fn()
  assert.deepEqual(h.seen.at(-1), [])
  assert.equal(h.reads.length, 1)
})

for (const status of [403, 404, 409]) {
  test(`waiting changes: a ${status} stops every read`, async () => {
    const h = harness({ answers: [() => Promise.reject(Object.assign(new Error('off'), { status }))] })
    start(h)
    await h.settle()
    assert.deepEqual(h.seen.at(-1), [])
    h.doc.dispatchEvent(new Event('visibilitychange'))
    h.win.dispatchEvent(new CustomEvent(PROPOSAL_SETTLED, { detail: { id: 'x', state: 'applied' } }))
    await h.settle()
    assert.equal(h.reads.length, 1)
    assert.equal(h.intervals[0].on, false)
  })
}

test('waiting changes: any other failure keeps the list and asks again (counter-check)', async () => {
  const h = harness({ answers: [fixture(), () => Promise.reject(Object.assign(new Error('down'), { status: 502 })), fixture()] })
  start(h)
  await h.settle()
  h.intervals[0].fn()
  await h.settle()
  assert.deepEqual(h.seen.at(-1), ['mine-1'], 'a failed read keeps the rows of the read before')
  assert.equal(h.intervals[0].on, true)
  h.doc.dispatchEvent(new Event('visibilitychange'))
  await h.settle()
  assert.equal(h.reads.length, 3)
  assert.equal(waitingOff(502), false)
  assert.equal(waitingOff(409), true)
})

test('waiting changes: the hook and the inbox read through the watcher, by the route of the pending list', () => {
  const hook = readFileSync(new URL('../../src/hooks/useWaitingAddonChanges.js', import.meta.url), 'utf8')
  assert.match(hook, /watchWaiting\(/)
  assert.equal(WAITING_PATH, '/api/addons/proposals?state=pending')
  const page = readFileSync(new URL('../../src/components/addons/WaitingChanges.jsx', import.meta.url), 'utf8')
  assert.match(page, /useWaitingAddonChanges\(/)
  const inbox = readFileSync(new URL('../../src/contexts/InboxContext.jsx', import.meta.url), 'utf8')
  assert.match(inbox, /useWaitingAddonChanges\(/)
  assert.match(inbox, /badgeText\(unread \+ waiting\)/)
})
