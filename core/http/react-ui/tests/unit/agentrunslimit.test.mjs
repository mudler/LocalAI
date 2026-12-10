import test from 'node:test'
import assert from 'node:assert/strict'
import { runsFieldState, runsOverServer } from '../../src/utils/agentRunsLimit.js'
import { agentPayload, emptyAgent } from '../../src/utils/chatAgents.js'
import { jobOfRun, waitSentence } from '../../src/utils/agentJobs.js'

test('Runs at once: no value is no extra limit', () => {
  assert.deepEqual(runsFieldState({ value: undefined, saved: 0, server: 8 }), { limited: false, state: 'none' })
  assert.deepEqual(runsFieldState({ value: 0, saved: 0, server: 8 }), { limited: false, state: 'none' })
})

test('Runs at once: a limit is set, at the most, over, or lowered by the server', () => {
  assert.equal(runsFieldState({ value: 2, saved: 2, server: 8 }).state, 'set')
  assert.equal(runsFieldState({ value: 8, saved: 8, server: 8 }).state, 'max')
  assert.equal(runsFieldState({ value: 12, saved: 2, server: 8 }).state, 'over')
  assert.equal(runsFieldState({ value: 4, saved: 4, server: 3 }).state, 'lowered')
  assert.equal(runsFieldState({ value: 5, saved: 2, server: 0 }).state, 'set', 'no cap is known')
})

test('Runs at once: the save is held only above the server limit', () => {
  assert.equal(runsOverServer({ value: 9, server: 8 }), true)
  assert.equal(runsOverServer({ value: 8, server: 8 }), false)
  assert.equal(runsOverServer({ value: 9, server: 0 }), false)
})

test('Runs at once: a form that never touched it sends nothing, 0 clears, N sets', () => {
  const base = { ...emptyAgent(), name: 'a' }
  assert.equal('runs_at_once' in agentPayload(base), false)
  assert.equal(agentPayload({ ...base, runs_at_once: 0 }).runs_at_once, 0)
  assert.equal(agentPayload({ ...base, runs_at_once: 3 }).runs_at_once, 3)
})

test('a trigger run that waits reads as Waiting, with its sentence', () => {
  const job = jobOfRun({ id: 'r1', status: 'running', due: 'x', waiting: { scope: 'agent', going: 2, limit: 2, place: 1 } }, 't1')
  assert.equal(job.status, 'queued')
  const t = (key, v) => `${key}:${v.going ?? ''}:${v.limit ?? ''}:${v.place ?? ''}`
  assert.match(waitSentence(t, job.waiting), /jobs\.wait\.agent:2:2/)
  assert.match(waitSentence(t, job.waiting), /jobs\.wait\.next/)
  assert.equal(jobOfRun({ id: 'r2', status: 'running', due: 'x' }, 't1').status, 'running')
})
