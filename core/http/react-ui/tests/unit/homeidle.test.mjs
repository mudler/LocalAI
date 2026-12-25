import test from 'node:test'
import assert from 'node:assert/strict'
import { idleState, promptCycle, nextPrompt, cycles, IDLE_RESUME_MS, IDLE_CYCLE_MS } from '../../src/utils/homeIdle.js'

test('home idle: less motion turns it off, whatever else is true', () => {
  assert.equal(idleState({ reduced: true }), 'off')
  assert.equal(idleState({ reduced: true, typing: true, hidden: true, hasText: true, departing: true }), 'off')
})

test('home idle: it runs only when nothing else is happening', () => {
  assert.equal(idleState(), 'on')
  assert.equal(idleState({}), 'on')
  for (const busy of ['hidden', 'typing', 'hasText', 'departing']) {
    assert.equal(idleState({ [busy]: true }), 'paused', busy)
  }
})

test('home idle: the prompts start with the box\'s own hint, without blanks or repeats', () => {
  assert.deepEqual(promptCycle('Message...', ['Summarize this', ' ', 'Message...', 'Explain that', undefined, 'Summarize this']), ['Message...', 'Summarize this', 'Explain that'])
  // No hint of its own (no model yet): only the examples; none at all: nothing.
  assert.deepEqual(promptCycle('', ['One']), ['One'])
  assert.deepEqual(promptCycle(undefined, undefined), [])
  assert.deepEqual(promptCycle('Message...', 'not a list'), ['Message...'])
})

test('home idle: the prompts go round, and one prompt stays', () => {
  assert.deepEqual([0, 1, 2].map(i => nextPrompt(i, 3)), [1, 2, 0])
  assert.equal(nextPrompt(0, 1), 0)
  assert.equal(nextPrompt(4, 0), 0)
})

test('home idle: the hint changes only when idle and with something to change to', () => {
  assert.equal(cycles('on', 3), true)
  assert.equal(cycles('on', 1), false)
  assert.equal(cycles('paused', 3), false)
  assert.equal(cycles('off', 3), false)
})

test('home idle: a prompt stays long enough to read and typing is given time', () => {
  assert.ok(IDLE_CYCLE_MS >= 3000)
  assert.ok(IDLE_RESUME_MS > IDLE_CYCLE_MS)
})
