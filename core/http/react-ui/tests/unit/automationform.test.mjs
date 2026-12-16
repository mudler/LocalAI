import assert from 'node:assert/strict'
import test from 'node:test'

import { conditionsPayload, conditionsToForm, looksLocal, opsFor, patternVerdict, readSample } from '../../src/utils/automationForm.js'

test('a pasted sample gives typed fields, records opened', () => {
  const { fields } = readSample('{"kind":"room","guests":3,"who":{"name":"Sam","vip":true}}')
  assert.deepEqual(fields.map((f) => [f.path, f.type]), [['kind', 'text'], ['guests', 'number'], ['who.name', 'text'], ['who.vip', 'yesno']])
  assert.equal(readSample('[1]').error, 'object')
  assert.equal(readSample('{').error, 'json')
})

test('conditions carry the type of their field and no value they do not use', () => {
  const out = conditionsPayload([{ path: 'a', op: 'exists', value: 'x' }, { path: '', op: 'is' }], [{ path: 'a', type: 'text' }])
  assert.deepEqual(JSON.parse(JSON.stringify(out)), [{ path: 'a', type: 'text', op: 'exists' }])
})

test('an edit of one condition keeps what the editor does not show on the others', () => {
  const when = [
    { path: 'result.tags', type: 'list', items: 'text', op: 'contains', value: 'vip', every: true },
    { path: 'result.items', type: 'list', op: 'count', cmp: 'gt', value: '2' },
    { path: 'sender', op: 'is', value: 'a@example.com' },
  ]
  const rows = conditionsToForm(when, 's1')
  rows[2] = { ...rows[2], value: 'b@example.com' }
  const out = JSON.parse(JSON.stringify(conditionsPayload(rows, [], { draft: true })))
  assert.deepEqual(out, [
    { path: 'result.tags', type: 'list', items: 'text', op: 'contains', value: 'vip', every: true },
    { path: 'result.items', type: 'list', op: 'count', cmp: 'gt', value: '2' },
    { path: 'sender', op: 'is', value: 'b@example.com' },
  ])
  rows[0] = { ...rows[0], path: 'other' }
  assert.equal(conditionsPayload(rows, [])[0].every, undefined, 'a condition on another field starts afresh')
})

test('a list of numbers, times or yes/no offers the operators of its items', () => {
  assert.deepEqual(opsFor('list', 'number'), ['eq', 'ne', 'gt', 'ge', 'lt', 'le', 'empty', 'exists', 'not_exists'])
  assert.ok(opsFor('list', 'time').includes('before'))
  assert.ok(!opsFor('list', 'yesno').includes('is'))
  assert.deepEqual(opsFor('list', 'text'), opsFor('list'))
})

test('a pattern preview says what RE2 would refuse', () => {
  assert.equal(patternVerdict('(?=a)', false, 'a').key, 'unsupported')
  assert.equal(patternVerdict('^room-\\d+$', false, 'room-4').key, 'matches')
  assert.equal(patternVerdict('(', false, 'x').key, 'invalid')
})

test('a home network address is told apart from a public one', () => {
  for (const o of ['http://localhost:8080', 'http://192.168.1.4', 'http://nas:8080', 'http://box.local']) assert.equal(looksLocal(o), true, o)
  for (const o of ['https://ai.example.com', 'http://8.8.8.8']) assert.equal(looksLocal(o), false, o)
})
