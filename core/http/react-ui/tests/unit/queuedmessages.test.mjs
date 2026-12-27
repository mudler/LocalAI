import test from 'node:test'
import assert from 'node:assert/strict'
import { foldQueue, queueState, refusal, takenLines } from '../../src/utils/queuedMessages.js'

const one = [{ id: 'p1', text: 'a' }]
const held = [{ id: 'p1', text: 'a', held: true }]
const line = { place: 1, timed_out: false }

test('queue state: only the person starts messages on hold', () => {
  const cases = [
    [{ running: true }, 'next', false],
    [{ running: true, loading: true }, 'loading', false],
    [{ running: true, pending: held }, 'held', false],
    [{ running: true, editing: true }, 'held', false],
    [{ lastTurn: 'stopped' }, 'stopped', true],
    [{ lastTurn: 'failed' }, 'failed', true],
    [{ lastTurn: 'interrupted' }, 'failed', true],
    [{ lastTurn: 'interrupted', resumes: true }, 'next', false],
    [{ lastTurn: 'done' }, 'idle', true],
    [{ wait: { timed_out: true } }, 'lapsed', true],
  ]
  for (const [input, kind, send] of cases) assert.deepEqual(queueState({ pending: one, ...input }), { kind, send }, JSON.stringify(input))
})

test('queue state: in the line of an agent Send now is never offered, as it can do nothing', () => {
  assert.deepEqual(queueState({ pending: one, wait: line }), { kind: 'line', send: false })
  assert.deepEqual(queueState({ pending: held, wait: line, lastTurn: 'stopped' }), { kind: 'line', send: false })
})

test('queue state: an edit that starts a turn when it ends says so, one after a stop stays on hold', () => {
  const owed = [{ ...held[0], starts_after_edit: true }]
  assert.deepEqual(queueState({ pending: owed, lastTurn: 'done' }), { kind: 'held', send: false })
  assert.deepEqual(queueState({ pending: held, lastTurn: 'stopped' }), { kind: 'stopped', send: true })
})

test('fold: up to four messages show, then all but the two newest fold', () => {
  const list = Array.from({ length: 9 }, (_, i) => ({ id: `p${i}` }))
  assert.equal(foldQueue(list.slice(0, 4)).early.length, 0)
  assert.equal(foldQueue(list).early.length, 7)
  assert.deepEqual(foldQueue(list).shown.map(p => p.id), ['p7', 'p8'])
})

test('refusal: tells a taken message from a removed one and from one that is held', () => {
  assert.equal(refusal({ status: 409, type: 'conflict' }), 'taken')
  assert.equal(refusal({ status: 409, type: 'message_held' }), 'elsewhere')
  assert.equal(refusal({ status: 404 }), 'removed')
  assert.equal(refusal({ status: 500 }), '')
  assert.equal(refusal(new Error('network')), '')
})

test('taken lines: the messages that left the queue for the transcript, one by one or joined', () => {
  const messages = [{ seq: 1, role: 'user', text: 'start' }]
  const pending = [{ id: 'p1', text: 'a' }, { id: 'p2', text: 'b' }]
  const after = (extra, left = []) => takenLines({ messages, pending }, { messages: [...messages, ...extra], pending: left })
  assert.deepEqual(after([{ seq: 2, role: 'user', text: 'a' }, { seq: 3, role: 'user', text: 'b' }]), [2, 3])
  assert.deepEqual(after([{ seq: 2, role: 'user', text: 'a\n\nb' }]), [2])
  assert.deepEqual(after([{ seq: 2, role: 'user', text: 'a' }], [pending[1]]), [2])
  assert.deepEqual(after([{ seq: 2, role: 'user', text: 'something else' }]), [])
  assert.deepEqual(after([{ seq: 2, role: 'user', text: 'a' }], pending), [], 'nothing left the queue')
})
