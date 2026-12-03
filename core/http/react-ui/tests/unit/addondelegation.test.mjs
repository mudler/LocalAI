import test from 'node:test'
import assert from 'node:assert/strict'
import { asksFor, bindingNote, delegationRequest } from '../../src/addons/delegationCalls.js'

test('delegation: a read is a GET of the add-on\'s own route', () => {
  assert.deepEqual(delegationRequest({ op: 'get', addonId: 'notes' }), {
    method: 'GET', path: '/api/addons/notes/delegation', headers: { Accept: 'application/json' },
  })
})

test('delegation: a change carries the own-session confirmation naming the add-on', () => {
  const r = delegationRequest({ op: 'set', addonId: 'notes', binding: 'b1', model: 'm1' })
  assert.equal(r.method, 'PUT')
  assert.equal(r.headers['X-LocalAI-Confirm'], 'notes')
  assert.deepEqual(r.body, { binding: 'b1', model: 'm1' })
  const c = delegationRequest({ op: 'clear', addonId: 'notes' })
  assert.equal(c.method, 'DELETE')
  assert.equal(c.headers['X-LocalAI-Confirm'], 'notes')
  assert.deepEqual(delegationRequest({ op: 'set', addonId: 'notes' }).body, { binding: '', model: '' })
})

test('delegation: a malformed call is refused before it is sent', () => {
  for (const call of [{ op: 'get', addonId: '../x' }, { op: 'get' }, { op: 'grant', addonId: 'notes' }, { op: 'set', addonId: 'notes', model: 'm'.repeat(256) }]) {
    assert.throws(() => delegationRequest(call), TypeError, JSON.stringify(call))
  }
})

test('delegation: the choices follow what the manifest asks for', () => {
  assert.deepEqual(asksFor(['connector.notify']), { connection: true, model: false })
  assert.deepEqual(asksFor(['model.chat', 'delegation.get']), { connection: false, model: true })
  assert.deepEqual(asksFor(undefined), { connection: false, model: false })
})

test('delegation: a connection that cannot carry a message says why', () => {
  assert.equal(bindingNote({ enabled: false, notifyChat: true }), 'off')
  assert.equal(bindingNote({ enabled: true, notifyChat: false }), 'noChat')
  assert.equal(bindingNote({ enabled: true, notifyChat: true }), '')
  assert.equal(bindingNote(undefined), '')
})
