import test from 'node:test'
import assert from 'node:assert/strict'
import { agentSetupRequest, allowedTools, asksFor, bindingNote, defaultTools, delegationRequest, toolOptions, unchangedTools } from '../../src/addons/delegationCalls.js'

test('delegation: a read is a GET of the add-on\'s own route', () => {
  assert.deepEqual(delegationRequest({ op: 'get', addonId: 'notes' }), {
    method: 'GET', path: '/api/addons/notes/delegation', headers: { Accept: 'application/json' },
  })
})

test('delegation: a change carries the own-session confirmation naming the add-on', () => {
  const r = delegationRequest({ op: 'set', addonId: 'notes', binding: 'b1', model: 'm1' })
  assert.equal(r.method, 'PUT')
  assert.equal(r.headers['X-LocalAI-Confirm'], 'notes')
  assert.deepEqual(r.body, { binding: 'b1', model: 'm1', agent: '', agentTools: [], agentToolHashes: {}, agentActs: [] })
  const c = delegationRequest({ op: 'clear', addonId: 'notes' })
  assert.equal(c.method, 'DELETE')
  assert.equal(c.headers['X-LocalAI-Confirm'], 'notes')
  assert.deepEqual(delegationRequest({ op: 'set', addonId: 'notes' }).body, { binding: '', model: '', agent: '', agentTools: [], agentToolHashes: {}, agentActs: [] })
})

test('delegation: a malformed call is refused before it is sent', () => {
  for (const call of [{ op: 'get', addonId: '../x' }, { op: 'get' }, { op: 'grant', addonId: 'notes' }, { op: 'set', addonId: 'notes', model: 'm'.repeat(256) }, { op: 'set', addonId: 'notes', agentTools: ['web_search'] }, { op: 'set', addonId: 'notes', agent: 'a', agentTools: [''] }]) {
    assert.throws(() => delegationRequest(call), TypeError, JSON.stringify(call))
  }
})

test('delegation: the choices follow what the manifest asks for', () => {
  assert.deepEqual(asksFor(['connector.notify']), { connection: true, model: false, agent: false, run: false, toolCalls: false, conversations: false, inbox: false, notifyInbox: true })
  assert.deepEqual(asksFor(['model.chat', 'delegation.get']), { connection: false, model: true, agent: false, run: false, toolCalls: false, conversations: false, inbox: false, notifyInbox: false })
  assert.deepEqual(asksFor(['agent.run', 'agent.result']), { connection: false, model: false, agent: true, run: true, toolCalls: false, conversations: false, inbox: false, notifyInbox: false })
  assert.deepEqual(asksFor(undefined), { connection: false, model: false, agent: false, run: false, toolCalls: false, conversations: false, inbox: false, notifyInbox: false })
  assert.deepEqual(asksFor(['tool.call']), { connection: false, model: false, agent: true, run: false, toolCalls: true, conversations: false, inbox: false, notifyInbox: false })
})

test('delegation: a connection that cannot carry a message says why', () => {
  assert.equal(bindingNote({ enabled: false, notifyChat: true }), 'off')
  assert.equal(bindingNote({ enabled: true, notifyChat: false }), 'noChat')
  assert.equal(bindingNote({ enabled: true, notifyChat: true }), '')
  assert.equal(bindingNote(undefined), '')
})

test('delegation: an agent goes with only the tools chosen for it, sorted and once', () => {
  const toolChoices = [{ name: 'crm_lookup', writes: true, hash: 'c1' }, { name: 'web_search', writes: false, hash: 's1' }]
  const r = delegationRequest({ op: 'set', addonId: 'notes', agent: 'ag1', agentTools: ['web_search', 'crm_lookup', 'web_search'], toolChoices, toolActs: ['act.spend'] })
  assert.deepEqual(r.body, { binding: '', model: '', agent: 'ag1', agentTools: ['crm_lookup', 'web_search'], agentToolHashes: { crm_lookup: 'c1', web_search: 's1' }, agentActs: ['act.spend'] })
  assert.equal(delegationRequest({ op: 'get', addonId: 'notes', agent: 'a b' }).path, '/api/addons/notes/delegation?agent=a%20b')
})

test('delegation: a tool the agent no longer has is not kept, and a new one is off', () => {
  assert.deepEqual(allowedTools(['a', 'b', 'new'], ['b', 'gone', 'a']), ['a', 'b'])
  assert.deepEqual(allowedTools(undefined, ['a']), [])
})

test('delegation: the tools offered are objects that say which may write or act', () => {
  const offered = [{ name: 'web_search', writes: false }, { name: 'mail_send', writes: true }, { name: 'doc_search' }, { name: 'web_search', writes: true }]
  assert.deepEqual(toolOptions(offered), [
    { name: 'doc_search', writes: true, private: false, defaultOn: false, hash: '', title: 'doc_search', description: '', source: '', sourceKind: '' },
    { name: 'mail_send', writes: true, private: false, defaultOn: false, hash: '', title: 'mail_send', description: '', source: '', sourceKind: '' },
    { name: 'web_search', writes: false, private: false, defaultOn: false, hash: '', title: 'web_search', description: '', source: '', sourceKind: '' },
  ])
  assert.deepEqual(allowedTools(offered, ['mail_send', 'gone']), ['mail_send'])
})

test('delegation: a newly picked agent starts with the tools the server ticks', () => {
  const offered = [
    { name: 'mail_send', writes: true },
    { name: 'web_search', writes: false, defaultOn: true },
    // Only reads, but the server does not tick it: another add-on's tool.
    { name: 'addon__mail__read', writes: false, sourceKind: 'addon' },
    { name: 'unknown', defaultOn: 'yes' },
  ]
  assert.deepEqual(defaultTools(offered), ['web_search'])
  assert.deepEqual(defaultTools(undefined), [])
  // The page does not decide: it ticks nothing that the server did not mark.
  assert.deepEqual(defaultTools([{ name: 'web_search', writes: false }]), [])
})

test('delegation: a save carries what the person saw, and a tool they did not see cannot be saved', () => {
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'notes', agent: 'ag1', agentTools: ['web_search'], toolChoices: [] }), TypeError)
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'notes', agent: 'ag1', agentTools: ['web_search'], toolChoices: [{ name: 'web_search' }] }), TypeError)
})

test('delegation: after a change, only the tools that are as the person saw them stay', () => {
  const before = [{ name: 'a', hash: '1' }, { name: 'b', hash: '2' }, { name: 'c', hash: '3' }]
  const after = [{ name: 'a', hash: '1' }, { name: 'b', hash: '9' }, { name: 'd', hash: '4' }]
  assert.deepEqual([...unchangedTools(before, after)], ['a'])
})

test('delegation: several agents go each with their own tools and what the person saw', () => {
  const agents = [
    { agent: 'ag1', agentTools: ['web_search'], toolChoices: [{ name: 'web_search', hash: 's1' }], toolActs: ['act.spend'] },
    { agent: '', agentTools: [] },
    { agent: 'ag2', agentTools: ['write_file'], toolChoices: [{ name: 'write_file', hash: 'w1' }], toolActs: [] },
  ]
  assert.deepEqual(delegationRequest({ op: 'set', addonId: 'notes', agents }).body, {
    binding: '', model: '', delegatedAgents: [
      { agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'] },
      { agent: 'ag2', agentTools: ['write_file'], agentToolHashes: { write_file: 'w1' }, agentActs: [] },
    ],
  })
  // One, or none, keeps the single-agent form.
  assert.deepEqual(delegationRequest({ op: 'set', addonId: 'notes', agents: agents.slice(0, 2) }).body,
    { binding: '', model: '', agent: 'ag1', agentTools: ['web_search'], agentToolHashes: { web_search: 's1' }, agentActs: ['act.spend'] })
  assert.deepEqual(delegationRequest({ op: 'set', addonId: 'notes', agents: [] }).body,
    { binding: '', model: '', agent: '', agentTools: [], agentToolHashes: {}, agentActs: [] })
  // A tool of one agent is not seen through another.
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'notes', agents: [agents[0], { agent: 'ag2', agentTools: ['web_search'], toolChoices: agents[2].toolChoices }] }), TypeError)
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'notes', agents: [agents[0], agents[0]] }), TypeError)
})

test('delegation: the agreement to show the tool names goes only with an agent', () => {
  const agents = [{ agent: 'ag1', agentTools: [], toolChoices: [], toolActs: [] }]
  assert.equal(delegationRequest({ op: 'set', addonId: 'notes', agents, showToolNames: true }).body.showToolNames, true)
  assert.equal('showToolNames' in delegationRequest({ op: 'set', addonId: 'notes', agents }).body, false)
  assert.equal('showToolNames' in delegationRequest({ op: 'set', addonId: 'notes', agents: [], showToolNames: true }).body, false)
})

test('delegation: an agent that cannot be read goes with the tool names alone', () => {
  const r = delegationRequest({ op: 'set', addonId: 'notes', agent: 'ag1', agentTools: ['web_search'], toolActs: ['act.spend'], unavailable: true })
  assert.deepEqual(r.body, { binding: '', model: '', agent: 'ag1', agentTools: ['web_search'], agentToolHashes: {}, agentActs: [] })
})

test('delegation: direct tool calls are sent only when the person allows them for an agent', () => {
  const toolChoices = [{ name: 'web_search', writes: false, hash: 's1' }]
  const choice = { op: 'set', addonId: 'notes', agent: 'ag1', agentTools: ['web_search'], toolChoices }
  assert.equal(delegationRequest({ ...choice, toolCalls: true }).body.toolCalls, true)
  assert.equal('toolCalls' in delegationRequest(choice).body, false)
  assert.equal('toolCalls' in delegationRequest({ op: 'set', addonId: 'notes', model: 'm', toolCalls: true }).body, false)
})

test('delegation: writing in conversations is asked for and agreed on its own', () => {
  assert.equal(asksFor(['conversation.get', 'conversation.post']).conversations, true)
  assert.equal(delegationRequest({ op: 'set', addonId: 'notes', conversations: true }).body.conversations, true)
  assert.equal('conversations' in delegationRequest({ op: 'set', addonId: 'notes', model: 'm' }).body, false)
})

test('delegation: notifying is asked for and agreed on its own', () => {
  assert.equal(asksFor(['inbox.post']).inbox, true)
  const body = (call) => delegationRequest({ op: 'set', addonId: 'notes', ...call }).body
  assert.equal(body({ inbox: true }).inbox, true)
  assert.equal('inbox' in body({ inbox: false }), false)
})

test('delegation: a tool option carries its title, description and source group as text', () => {
  const [t] = toolOptions([{ name: 'crm_lookup', hash: 'h', title: 'Crm lookup', description: '<b>Find</b>', source: 'crm', sourceKind: 'mcp' }])
  assert.deepEqual(t, { name: 'crm_lookup', writes: true, private: false, defaultOn: false, hash: 'h', title: 'Crm lookup', description: '<b>Find</b>', source: 'crm', sourceKind: 'mcp' })
  assert.equal(toolOptions([{ name: 'x', sourceKind: 'evil' }])[0].sourceKind, '')
})

test('delegation: a save sends several connections with purposes, the first as the binding, and agents with roles', () => {
  const r = delegationRequest({ op: 'set', addonId: 'helper', inbox: true,
    connections: [{ binding: 'b1', purposes: ['questions'] }, { binding: 'b2', purposes: ['questions', 'results', 'results'] }],
    agents: [{ agent: 'ag1', roles: ['worker'] }] })
  assert.equal(r.body.binding, 'b1')
  assert.deepEqual(r.body.connections, [{ binding: 'b1', purposes: ['questions'] }, { binding: 'b2', purposes: ['questions', 'results'] }])
  assert.deepEqual(r.body.delegatedAgents, [{ agent: 'ag1', agentTools: [], agentToolHashes: {}, agentActs: [], roles: ['worker'] }])
  assert.equal(r.headers['X-LocalAI-Confirm'], 'helper')
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'helper', binding: 'b2', connections: [{ binding: 'b1' }] }), TypeError)
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'helper', connections: [{ binding: 'b1' }, { binding: 'b1' }] }), TypeError)
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'helper', connections: [{ binding: 'b1', purposes: ['Bad!'] }] }), TypeError)
  assert.throws(() => delegationRequest({ op: 'set', addonId: 'helper', agents: [{ agent: 'ag1', roles: ['../x'] }] }), TypeError)
  assert.equal('connections' in delegationRequest({ op: 'set', addonId: 'helper', binding: 'b1' }).body, false, 'an older form stays as it was')
})

test('agent setup: a read, and an apply that carries the confirmation, the revision and the changes', () => {
  assert.deepEqual(agentSetupRequest({ op: 'get', addonId: 'helper' }), { method: 'GET', path: '/api/addons/helper/agent-setup', headers: { Accept: 'application/json' } })
  const r = agentSetupRequest({ op: 'apply', addonId: 'helper', agent: 'ag1', revision: 'r1', changes: [{ op: 'addAddon', value: 'helper' }, { op: 'grant', value: 'act.addons' }] })
  assert.equal(r.method, 'POST')
  assert.equal(r.headers['X-LocalAI-Confirm'], 'helper')
  assert.deepEqual(r.body, { agent: 'ag1', revision: 'r1', changes: [{ op: 'addAddon', value: 'helper' }, { op: 'grant', value: 'act.addons' }] })
  assert.throws(() => agentSetupRequest({ op: 'apply', addonId: 'helper', agent: 'ag1', changes: [{ op: 'addAddon', value: 'helper' }] }), TypeError)
  assert.throws(() => agentSetupRequest({ op: 'apply', addonId: 'helper', agent: 'ag1', revision: 'r1', changes: [] }), TypeError)
  assert.throws(() => agentSetupRequest({ op: 'apply', addonId: 'helper', agent: 'ag1', revision: 'r1', changes: [{ op: 'rename', value: 'x' }] }), TypeError)
  assert.throws(() => agentSetupRequest({ op: 'apply', addonId: 'Bad', agent: 'ag1', revision: 'r1', changes: [{ op: 'addAddon', value: 'x' }] }), TypeError)
})
