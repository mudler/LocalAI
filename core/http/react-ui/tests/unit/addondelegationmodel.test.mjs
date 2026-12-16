import test from 'node:test'
import assert from 'node:assert/strict'
import { delegationRequest, toolOptions } from '../../src/addons/delegationCalls.js'
import {
  addOtherAgent, assignRole, attentionItems, canAddOther, choiceSignature, copiedTicks, draftCall, draftChanges, draftOf, newDefaults, sendsByDefault, takeRole, filterTools, groupTools, needsConfirm, setupStatus, tick, tickCounts, toolFacts, undoCall,
} from '../../src/addons/delegationModel.js'
import { forgetSetupPrompt, noteSetupPrompt, setupPrompts } from '../../src/utils/setupPrompt.js'
import { trackApprovals } from '../../src/utils/setupPage.js'

const asks = { connection: true, model: true, agent: true, run: true, toolCalls: true, conversations: true, inbox: true }
const READ = { name: 'web_search', writes: false, hash: 'h1' }
const WRITE = { name: 'addon__notes__save', writes: true, hash: 'h2' }
const choices = { a1: { tools: [WRITE, READ], acts: [], unavailable: false } }
const stored = (over = {}) => ({
  delegation: 'd1', binding: '', model: '', toolCalls: false, conversations: false, inbox: false, toolNamesShown: true, severalAgents: true,
  agents: [{ id: 'a1', name: 'Writer' }], bindings: [],
  delegatedAgents: [{ agent: 'a1', agentTools: ['web_search'] }],
  ...over,
})

test('setup: a stored choice read back is no change, and each edit is one', () => {
  const view = stored()
  const draft = draftOf(view, choices)
  assert.deepEqual(draftChanges(view, draft, choices), [])
  assert.deepEqual(draftChanges(view, { ...draft, inbox: true, model: 'm' }, choices).map(c => c.kind), ['model', 'inbox'])
  assert.deepEqual(draftChanges(view, { ...draft, agents: [{ agent: 'a1', agentTools: ['addon__notes__save'] }] }, choices), [
    { kind: 'toolsMore', agent: 'a1', count: 1 },
    { kind: 'toolsFewer', agent: 'a1', count: 1 },
  ])
  assert.deepEqual(draftChanges(view, { ...draft, agents: [{ agent: '', agentTools: [] }] }, choices), [{ kind: 'agentRemoved', agent: 'a1' }])
  assert.equal(needsConfirm(view, asks), false)
  assert.equal(needsConfirm(stored({ toolNamesShown: false }), asks), true)
  assert.equal(needsConfirm(stored({ delegatedAgents: [{ agent: 'a1', agentTools: [], reconfirm: true }] }), asks), true)
})

test('setup: what needs the person comes from what is stored', () => {
  assert.deepEqual(attentionItems(stored(), choices, asks), [])
  assert.equal(setupStatus(stored(), []), 'ready')
  assert.equal(setupStatus({ delegation: '' }, []), 'unset')
  const view = stored({
    binding: 'b1', bindings: [{ id: 'b1', kind: 'mail', enabled: false }], severalAgents: false,
    delegatedAgents: [
      { agent: 'a1', agentTools: ['addon__notes__save'], reconfirm: true, toolsChanged: ['web_search'] },
      { agent: 'a2', agentTools: [], reconfirm: true },
      { agent: 'a3', agentGone: true },
    ],
  })
  const items = attentionItems(view, choices, asks)
  assert.deepEqual(items.map(i => i.kind), ['toolsChanged', 'noGrant', 'reconfirm', 'agentGone', 'oneAgent', 'bindingOff'])
  assert.equal(setupStatus(view, items), 'attention')
  // The grant for the add-on's actions, for all add-ons or this one, settles it.
  for (const grant of ['act.addons', 'act.addons:notes']) {
    const held = { a1: { ...choices.a1, acts: [grant] } }
    assert.equal(attentionItems(view, held, asks).some(i => i.kind === 'noGrant'), false)
  }
  assert.deepEqual(attentionItems(stored({ binding: 'gone' }), choices, asks).map(i => i.kind), ['bindingGone'])
})

test('setup: Undo sends back exactly what the person had', () => {
  assert.deepEqual(undoCall('notes', stored({ delegation: '' }), choices), { op: 'clear', addonId: 'notes' })
  const call = undoCall('notes', stored(), choices)
  const body = delegationRequest(call).body
  assert.deepEqual(body, { binding: '', model: '', agent: 'a1', agentTools: ['web_search'], agentToolHashes: { web_search: 'h1' }, agentActs: [], showToolNames: true })
  // Nothing that was off is turned on, and the names stay hidden if they were.
  assert.equal(undoCall('notes', stored({ toolNamesShown: false }), choices).showToolNames, false)
})

test('setup: Undo is not offered when it could not be exact', () => {
  // A choice that waited for a confirmation was narrower than the agent now is.
  assert.equal(undoCall('notes', stored({ delegatedAgents: [{ agent: 'a1', agentTools: [], reconfirm: true }] }), choices), null)
  assert.equal(undoCall('notes', stored({ delegatedAgents: [{ agent: 'a9', agentTools: [] }] }), choices), null)
  assert.equal(undoCall('notes', stored(), { a1: { tools: [], acts: [], unavailable: true } }), null)
  assert.equal(undoCall('notes', stored({ severalAgents: false, delegatedAgents: [{ agent: 'a1', agentTools: [] }, { agent: 'a1', agentTools: [] }] }), choices), null)
  assert.equal(undoCall('notes', null, choices), null)
  assert.notEqual(choiceSignature(stored()), choiceSignature(stored({ inbox: true })))
  assert.equal(choiceSignature(stored()), choiceSignature(stored({ agents: [] })))
})

test('tool picker: the server\'s details are used, and the name stands in without them', () => {
  const [full] = toolOptions([{ name: 'addon__notes__save', writes: true, hash: 'h', title: 'Save a note', description: 'Writes a note.', source: 'Notes', sourceKind: 'addon', other: 'x' }])
  assert.deepEqual(Object.keys(full).sort(), ['defaultOn', 'description', 'hash', 'name', 'private', 'source', 'sourceKind', 'title', 'writes'])
  const mine = toolFacts(full, { addonId: 'notes', addonTitle: 'Notes' })
  assert.deepEqual([mine.title, mine.short, mine.mine, mine.group], ['Save a note', 'save', true, 'addon:Notes'])
  const bare = toolFacts({ name: 'addon__mail__send' }, { addonId: 'notes' })
  assert.deepEqual([bare.title, bare.kind, bare.source, bare.writes, bare.mine], ['send', 'addon', 'mail', true, false])
  // Nothing says it is built in, so it is not claimed to be.
  assert.equal(toolFacts({ name: 'web_search', writes: false }).kind, 'other')
})

test('tool picker: groups, filters, bulk ticks and counts', () => {
  const facts = [
    { name: 'a_files', writes: false, source: 'Files', sourceKind: 'mcp' },
    { name: 'web_search', writes: false, source: 'Web', sourceKind: 'builtin', title: 'Search the web' },
    { name: 'addon__notes__save', writes: true },
    { name: 'addon__mail__send', writes: true },
  ].map(t => toolFacts(t, { addonId: 'notes', addonTitle: 'Notes' }))
  assert.deepEqual(groupTools(facts).map(g => g.source), ['Notes', 'mail', 'Web', 'Files'])
  assert.deepEqual(filterTools(facts, 'the web').map(f => f.name), ['web_search'])
  assert.deepEqual(filterTools(facts, '', 'write').map(f => f.name), ['addon__notes__save', 'addon__mail__send'])
  assert.deepEqual(filterTools(facts, 'files', 'write'), [])
  assert.deepEqual(tick(['b'], ['a', 'b'], true), ['a', 'b'])
  assert.deepEqual(tick(['a', 'b'], ['a'], false), ['b'])
  assert.deepEqual(tickCounts(facts, ['web_search', 'addon__notes__save']), { total: 4, ticked: 2, read: 1, write: 1, reads: 2, writes: 2 })
})

test('tool picker: copying ticks takes only the very same tool', () => {
  const from = { tools: [READ, WRITE, { name: 'other', hash: 'x' }], ticked: ['web_search', 'addon__notes__save', 'other'] }
  assert.deepEqual(copiedTicks(from, [READ, { ...WRITE, hash: 'changed' }]), ['web_search'])
  assert.deepEqual(copiedTicks({ ...from, ticked: [] }, [READ, WRITE]), [])
})

test('after an install: the prompt waits for new add-ons only, until it is dismissed', async () => {
  const api = trackApprovals({ queue: async () => ({ items: [{ addonId: 'fresh', operationId: '1', jobId: 'j' }, { addonId: 'newer', operationId: '2', jobId: 'k' }] }) }, () => {})
  await api.queue({ items: [{ addonId: 'fresh', operationId: '1', action: 'install' }, { addonId: 'newer', operationId: '2', action: 'upgrade' }] })
  assert.deepEqual(setupPrompts(), ['fresh'])
  noteSetupPrompt('fresh')
  noteSetupPrompt('../x')
  assert.deepEqual(setupPrompts(), ['fresh'])
  forgetSetupPrompt('fresh')
  assert.deepEqual(setupPrompts(), [])
})

const roleView = (agents, over = {}) => stored({
  roles: [{ id: 'worker', title: 'Does the work', required: true }, { id: 'checker', title: 'Checks' }],
  agents: [{ id: 'a1', name: 'Writer' }, { id: 'a2', name: 'Reader' }],
  delegatedAgents: agents,
  ...over,
})

test('setup: an agent stored without a role is an other agent of an add-on with roles', () => {
  const view = roleView([{ agent: 'a1', agentTools: [], roles: ['worker'] }, { agent: 'a2', agentTools: [], roles: [] }])
  assert.deepEqual(draftOf(view, choices).agents.map(a => Boolean(a.extra)), [false, true])
  // Without declared roles there are no others.
  assert.equal('extra' in draftOf(stored(), choices).agents[0], false)
})

test('setup: taking the last role keeps an other agent and removes the rest', () => {
  const rows = [{ key: 1, agent: 'a1', agentTools: [], roles: ['worker'] }, { key: 2, agent: 'a2', agentTools: [], roles: ['checker'], extra: true }]
  assert.deepEqual(takeRole(rows, 1, 'worker').map(r => r.agent), ['a2'])
  assert.deepEqual(takeRole(rows, 2, 'checker').map(r => [r.agent, r.roles]), [['a1', ['worker']], ['a2', []]])
  // A role that moves to another agent treats its former holder the same way.
  assert.deepEqual(assignRole(rows, 'checker', 'a1', () => null).map(r => [r.agent, r.roles]), [['a1', ['worker', 'checker']], ['a2', []]])
  assert.deepEqual(assignRole(rows, 'worker', 'a2', () => null).map(r => r.agent), ['a2'])
})

test('setup: an other agent can be added while there is room for one', () => {
  const view = roleView([])
  const empty = [{ key: 1, agent: '', agentTools: [], roles: [] }]
  assert.equal(canAddOther(view, empty), true)
  const added = addOtherAgent(empty, () => ({ key: 2, agent: '', agentTools: [], roles: [] }))
  assert.deepEqual(added.map(r => [r.key, r.extra]), [[2, true]])
  assert.equal(canAddOther(view, added), false, 'one empty choice at a time')
  assert.equal(canAddOther(view, [{ agent: 'a1', roles: ['worker'] }, { agent: 'a2', roles: [], extra: true }]), false, 'no agent is left')
  assert.equal(canAddOther({ ...view, severalAgents: false }, empty), false)
  assert.equal(canAddOther(stored(), empty), false, 'without roles the plain button does this')
  const many = Array.from({ length: 17 }, (_, i) => ({ id: `a${i}` }))
  assert.equal(canAddOther({ ...view, agents: many }, many.slice(0, 16).map(a => ({ agent: a.id, roles: [] }))), false)
})

test('setup: an other agent is saved with an empty list of roles', () => {
  const view = roleView([{ agent: 'a1', agentTools: ['web_search'], roles: ['worker'] }])
  const draft = draftOf(view, choices)
  draft.agents.push({ agent: 'a2', agentTools: [], roles: [], extra: true })
  assert.deepEqual(draftChanges(view, draft, choices), [{ kind: 'agentAdded', agent: 'a2' }])
  const body = delegationRequest(draftCall('notes', view, draft, choices, asks)).body
  assert.deepEqual(body.delegatedAgents.map(a => [a.agent, a.roles]), [['a1', ['worker']], ['a2', []]])
})

test('setup: a connection is new by default when added, made a default or given a purpose', () => {
  const bindings = [{ id: 'b1' }, { id: 'b2' }, { id: 'quiet', notifyChat: false }, { id: 'gone', unavailable: true }, { id: 'off', enabled: false }]
    .map(b => ({ enabled: true, notifyChat: true, ...b }))
  const view = stored({ asks: ['connector.notify'], bindings, connections: [{ binding: 'b1', purposes: ['results'], default: true }], purposes: [{ id: 'results' }, { id: 'alerts' }], notificationDestinations: true })
  const to = connections => newDefaults(view, connections).map(c => c.binding)
  const kept = { binding: 'b1', purposes: ['results'], default: true, channels: [] }
  assert.deepEqual(to([kept]), [])
  assert.deepEqual(to([]), [])
  assert.deepEqual(to([kept, { binding: 'b2', purposes: ['alerts'], default: true }]), ['b2'])
  assert.deepEqual(to([{ ...kept, purposes: ['results', 'alerts'] }]), ['b1'])
  assert.deepEqual(to([{ ...kept, purposes: ['alerts'] }]), ['b1'])
  // Set aside, without a chat, gone, switched off or taking nothing: no message goes there by default.
  for (const c of [{ binding: 'b2', purposes: ['alerts'], default: false }, { binding: 'quiet', purposes: ['alerts'], default: true },
    { binding: 'gone', purposes: ['alerts'], default: true }, { binding: 'off', purposes: ['alerts'], default: true }, { binding: 'b2', purposes: [], default: true }]) {
    assert.deepEqual(to([kept, c]), [], JSON.stringify(c))
  }
  const off = stored({ ...view, connections: [{ binding: 'b1', purposes: ['results'], default: false }] })
  assert.deepEqual(newDefaults(off, [kept]).map(c => c.binding), ['b1'])
  // An add-on that sends no message has no default destination.
  assert.equal(sendsByDefault({ ...view, asks: ['connector.actions'] }, kept), false)
})
