import test from 'node:test'
import assert from 'node:assert/strict'
import { FIRST_CONNECT_GRACE_MS, joinBody, joinView, isIdle, normaliseOffer, offerChanged, offerFields, stateTone, STATE_TONES } from '../../src/utils/instanceJoin.js'

const STATES = ['none', 'connecting', 'waiting_approval', 'connected', 'reconnecting', 'paused', 'stopping', 'ended', 'left']

test('instance join: every state has a tone', () => {
  assert.equal(stateTone('connected'), 'ok')
  for (const state of ['connecting', 'waiting_approval', 'reconnecting', 'stopping']) assert.equal(stateTone(state), 'warn', state)
  assert.equal(stateTone('paused'), 'idle')
  assert.equal(stateTone('ended'), 'error')
  assert.equal(stateTone('none'), 'idle')
  assert.equal(stateTone('left'), 'idle')
  assert.equal(stateTone('something-new'), 'idle')
  for (const state of STATES) assert.ok(['ok', 'warn', 'idle', 'error'].includes(stateTone(state)), state)
  assert.ok(Object.keys(STATE_TONES).every(state => STATES.includes(state)))
})

test('instance join: none and left show the link form, the rest show the status', () => {
  assert.deepEqual(STATES.filter(isIdle), ['none', 'left'])
  assert.equal(isIdle(undefined), true)
})

test('instance join: the offer numbers are whole numbers inside their bounds', () => {
  const ok = fields => normaliseOffer({ enabled: true, max_loads: '2', memory_percent: '50', ...fields })
  assert.deepEqual(ok({}).offer, { enabled: true, max_loads: 2, memory_percent: 50 })
  assert.deepEqual(ok({ max_loads: '0', memory_percent: '0' }).offer, { enabled: true, max_loads: 0, memory_percent: 0 })
  assert.equal(ok({ max_loads: '64', memory_percent: '100' }).offer.max_loads, 64)
  assert.equal(ok({ max_loads: '65' }).offer, null)
  assert.equal(ok({ memory_percent: '101' }).offer, null)
  for (const bad of ['', '-1', '1.5', 'a', '1e2']) {
    assert.equal(ok({ max_loads: bad }).errors.max_loads, true, bad)
    assert.equal(ok({ memory_percent: bad }).errors.memory_percent, true, bad)
  }
  assert.deepEqual(normaliseOffer({ enabled: false, max_loads: 3, memory_percent: 10 }).offer, { enabled: false, max_loads: 3, memory_percent: 10 })
})

test('instance join: the fields of a missing offer are the defaults', () => {
  assert.deepEqual(offerFields(null), { enabled: true, max_loads: '0', memory_percent: '0' })
  assert.deepEqual(offerFields({ enabled: false, max_loads: 4, memory_percent: 70 }), { enabled: false, max_loads: '4', memory_percent: '70' })
})

test('instance join: the join body always carries an offer', () => {
  const body = joinBody({ link: '  localai://join?v=1  ', nodeName: ' box ', fields: offerFields(null) })
  assert.deepEqual(body, { link: 'localai://join?v=1', node_name: 'box', offer: { enabled: true, max_loads: 0, memory_percent: 0 } })
  assert.deepEqual(joinBody({ link: 'x', nodeName: '', fields: offerFields({ enabled: false, max_loads: 1, memory_percent: 5 }) }).offer, { enabled: false, max_loads: 1, memory_percent: 5 })
  assert.equal('node_name' in joinBody({ link: 'x', nodeName: ' ', fields: offerFields(null) }), false)
  assert.equal(joinBody({ link: 'x', nodeName: 'a', fields: { enabled: true, max_loads: '99', memory_percent: '0' } }), null)
})

test('instance join: an offer is changed when a field differs from the server', () => {
  const held = { enabled: true, max_loads: 2, memory_percent: 30 }
  assert.equal(offerChanged(offerFields(held), held), false)
  assert.equal(offerChanged({ ...offerFields(held), max_loads: '3' }, held), true)
  assert.equal(offerChanged({ ...offerFields(held), enabled: false }, held), true)
  assert.equal(offerChanged({ ...offerFields(held), memory_percent: 'x' }, held), true)
})

test('instance join: the first connection shows as connecting, without an error', () => {
  const joined = Date.parse('2026-12-28T10:00:00Z')
  const status = (state, extra = {}) => ({ state, joined_at: '2026-12-28T10:00:00Z', last_error: 'tunnel: not attached yet', ...extra })
  const soon = joined + 3000
  assert.deepEqual(joinView(status('reconnecting'), soon), { state: 'connecting', error: '' })
  assert.deepEqual(joinView(status('connecting'), soon), { state: 'connecting', error: '' })
  const late = joined + FIRST_CONNECT_GRACE_MS + 1
  assert.deepEqual(joinView(status('reconnecting'), late), { state: 'reconnecting', error: 'tunnel: not attached yet' })
  assert.deepEqual(joinView(status('connected', { last_error: '' }), soon), { state: 'connected', error: '' })
  assert.deepEqual(joinView(status('ended', { last_error: 'refused' }), soon), { state: 'ended', error: 'refused' })
  assert.deepEqual(joinView({ state: 'reconnecting', last_error: 'x' }, soon), { state: 'reconnecting', error: 'x' })
})
