import test from 'node:test'
import assert from 'node:assert/strict'
import { allowSendBody, sendAllowed, sendChoices, sendRows, sendState, setMaySend } from '../../src/utils/sendList.js'
import { agentPayload, emptyAgent } from '../../src/utils/chatAgents.js'

const kinds = [{ kind: 'chatty' }, { kind: 'code', tool_only: true }]
const bindings = [
  { id: 'b1', name: 'Team', kind: 'chatty', enabled: true, channels: [{ id: 'C1', label: 'ops', approved: true }, { id: 'C2', label: 'new', approved: false }] },
  { id: 'b2', name: 'Off', kind: 'chatty', enabled: false, channels: [{ id: 'C3', approved: true }] },
  { id: 'b3', name: 'Code', kind: 'code', enabled: true, channels: [{ id: 'C4', approved: true }] },
  { id: 'b4', name: 'Token', kind: 'chatty', enabled: true, credentials_only: true, channels: [{ id: 'C5', approved: true }] },
]

test('send list: only approved channels of connections that can receive are offered, and not twice', () => {
  assert.deepEqual(sendChoices([], bindings, kinds).map((c) => `${c.connection}/${c.channel}`), ['b1/C1', 'b2/C3'])
  assert.deepEqual(sendChoices([{ connection: 'b1', channel: 'C1' }], bindings, kinds).map((c) => c.channel), ['C3'])
})

test('send list: a stored entry that cannot be used says why', () => {
  const rows = sendRows([
    { connection: 'b1', channel: 'C1' }, { connection: 'b1', channel: 'C2' }, { connection: 'b1', channel: 'gone' },
    { connection: 'nope', channel: 'C1' }, { connection: 'b2', channel: 'C3' }, { connection: 'b3', channel: 'C4' }, { connection: '', channel: '' },
  ], bindings, kinds)
  assert.deepEqual(rows.map((r) => r.state), ['ok', 'no_channel', 'no_channel', 'gone', 'off', 'unavailable', 'unchosen'])
  assert.equal(rows[0].name, 'Team')
  assert.equal(rows[0].label, 'ops')
})

test('send list: the body carries the list once the agent has it, and an empty one clears it', () => {
  assert.equal('send_to' in agentPayload(emptyAgent()), false)
  assert.deepEqual(agentPayload({ ...emptyAgent(), send_to: [] }).send_to, [])
  assert.deepEqual(agentPayload({ ...emptyAgent(), send_to: [{ connection: 'b1', channel: 'C1', x: 1 }] }).send_to, [{ connection: 'b1', channel: 'C1' }])
})

test('send list: the automation switch reads the act of the trigger and the grant of the agent', () => {
  assert.deepEqual(sendState(['act.files'], null), { on: false, allowed: true })
  assert.deepEqual(sendState(['act.send'], { builtins: [] }), { on: true, allowed: false })
  assert.equal(sendAllowed({ builtins: ['act.send'] }), true)
})

test('send list: allowing an agent keeps what it had, also without a permission list', () => {
  const body = allowSendBody({ name: 'A', model: 'm', builtins: ['memory.write'], addons: ['office'], network: 'all' })
  assert.deepEqual(body.builtins, ['memory.write', 'act.send'])
  assert.deepEqual(body.addons, ['office'])
  assert.equal(body.network, 'all')
  assert.equal('folders' in body, false)
  assert.equal('send_to' in body, false)
  assert.deepEqual(allowSendBody({ name: 'A', builtins: [] }).builtins, ['triggers.propose', 'triggers.run', 'talkback.channels', 'files.upload', 'act.send'])
})

test('send list: the editor switch does not turn off the connector grants of an agent without a list', () => {
  assert.deepEqual(setMaySend([], true), ['triggers.propose', 'triggers.run', 'talkback.channels', 'files.upload', 'act.send'])
  assert.deepEqual(setMaySend(['memory.write'], true), ['memory.write', 'act.send'])
  assert.deepEqual(setMaySend(['memory.write', 'act.send'], false), ['memory.write'])
})
