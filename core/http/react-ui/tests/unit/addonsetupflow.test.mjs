import test from 'node:test'
import assert from 'node:assert/strict'
import { agentSetupRequest, asksForSomething, delegationRequest } from '../../src/addons/delegationCalls.js'
import {
  assignRole, attentionItems, destinationChoices, missingDefaults, choiceSignature, chosenSignature, connectionsCall, lacksPurpose, draftCall, draftChanges, draftOf, emptyRoles, keyWords, undoCall,
} from '../../src/addons/delegationModel.js'
import {
  agentChanges, agentDifference, changeOptions, confirmsOthers, initialTicks, panelDraft, previewChanges, stepsFor, toolTicks, undoChanges,
} from '../../src/addons/setupFlow.js'
import { isAddonEntry } from '../../src/addons/sdk.js'
import { legacyDetailTarget } from '../../src/utils/addonSettings.js'

const asks = { connection: true, model: false, agent: true, run: true, toolCalls: true, conversations: true, inbox: false, notifyInbox: true }
const READ = { name: 'web_search', writes: false, defaultOn: true, hash: 'h1' }
const OTHER = { name: 'addon__mail__read', writes: false, sourceKind: 'addon', hash: 'h4' }
const WRITE = { name: 'addon__notes__save', writes: true, hash: 'h2' }
const OWN = { name: 'search_files', writes: false, private: true, hash: 'h3' }
const ROLES = [{ id: 'work', title: 'Does the work', required: true }, { id: 'check', title: 'Checks', titles: { it: 'Controlla' } }]
const PURPOSES = [{ id: 'ask', title: 'Questions' }, { id: 'done', title: 'Results' }]
const view = (over = {}) => ({
  delegation: 'd1', model: '', toolCalls: false, conversations: false, inbox: false, toolNamesShown: true, severalAgents: true,
  binding: 'b1', connections: [{ binding: 'b1', purposes: ['ask'] }], roles: ROLES, purposes: PURPOSES,
  agents: [{ id: 'a1', name: 'One' }, { id: 'a2', name: 'Two' }],
  bindings: [{ id: 'b1', name: 'Bot', enabled: true, notifyChat: true }, { id: 'b2', name: 'Work', enabled: false, notifyChat: true }],
  delegatedAgents: [{ agent: 'a1', agentTools: ['web_search'], roles: ['work'] }],
  ...over,
})
const choices = { a1: { tools: [READ, WRITE, OWN], acts: [] }, a2: { tools: [READ], acts: ['act.send'] } }
const SETUP = {
  suggestion: { skills: ['notes'], instructions: ' Read first. ', instructionsByLanguage: { it: 'Leggi prima.' }, acts: [{ grant: 'act.addons', reason: 'to write' }] },
}
const AGENT = { id: 'a2', has: { addon: false, skills: [], instructions: false, acts: [] } }

test('panel: no act grant starts ticked, and only ticks become changes', () => {
  const options = changeOptions(SETUP, AGENT, 'it-IT')
  const ticks = initialTicks(options)
  assert.deepEqual(ticks.acts, [])
  assert.equal(options.instructions.text, 'Leggi prima.')
  assert.deepEqual(agentChanges('notes', options, ticks, '  as shown  ').map(c => [c.op, c.value]), [
    ['addAddon', 'notes'], ['addSkill', 'notes'], ['appendInstructions', 'as shown'],
  ])
  assert.deepEqual(agentChanges('notes', options, { addon: false, skills: [], instructions: true, acts: [] }, '   '), [])
  const has = changeOptions(SETUP, { has: { addon: true, skills: ['notes'], instructions: true, acts: ['act.addons'] } })
  assert.deepEqual(agentChanges('notes', has, { addon: true, skills: ['notes'], instructions: true, acts: ['act.addons'] }, 'x'), [])
  assert.deepEqual(previewChanges([{ op: 'appendInstructions' }, { op: 'grant' }]), [{ op: 'grant' }])
})

test('panel: its steps follow what the add-on asks', () => {
  assert.deepEqual(stepsFor(asks, SETUP), ['agent', 'changes', 'tools', 'reach', 'review'])
  assert.deepEqual(stepsFor(asks, null), ['agent', 'tools', 'reach', 'review'])
  assert.deepEqual(stepsFor({ connection: true }, null), ['reach', 'review'])
  assert.equal(asksForSomething(['delegation.get']), false)
  assert.equal(asksForSomething(['agent.run']), true)
})

test('panel: ticks start where the server says, and a changed tool goes off', () => {
  assert.deepEqual(toolTicks({ after: [READ, WRITE, OWN, OTHER] }), ['web_search'])
  // A tool the person ticked stays ticked, whatever it starts as.
  assert.deepEqual(toolTicks({ before: [OTHER], ticked: [OTHER.name], after: [OTHER, READ], seen: [OTHER.name] }), [OTHER.name, 'web_search'])
  assert.deepEqual(toolTicks({ after: [OTHER, READ], stored: { agentTools: [OTHER.name] } }), [OTHER.name])
  assert.deepEqual(toolTicks({ after: [READ, WRITE], stored: { agentTools: ['addon__notes__save'] } }), ['addon__notes__save'])
  const after = [{ ...READ, hash: 'changed' }, WRITE, { name: 'new_read', writes: false, defaultOn: true, hash: 'n' }]
  assert.deepEqual(toolTicks({ before: [READ, WRITE], ticked: ['web_search', 'addon__notes__save'], after, seen: ['web_search', 'addon__notes__save'] }), ['addon__notes__save', 'new_read'])
  assert.deepEqual(toolTicks({ before: [READ], ticked: [], after, stored: { agentTools: [] }, seen: ['web_search'] }), [])
})

test('roles: one agent each, an agent left with none goes, and words follow the language', () => {
  const rows = [{ agent: 'a1', roles: ['work'] }, { agent: 'a2', roles: ['check'] }]
  assert.deepEqual(assignRole(rows, 'work', 'a2', () => ({})), [{ agent: 'a2', roles: ['check', 'work'] }])
  assert.deepEqual(assignRole([{ agent: 'a1', roles: ['work', 'check'] }], 'check', 'a3', (agent) => ({ agent })), [{ agent: 'a1', roles: ['work'] }, { agent: 'a3', roles: ['check'] }])
  assert.deepEqual(emptyRoles(ROLES, rows.slice(0, 1)).map(r => r.id), ['check'])
  assert.equal(keyWords(ROLES[1], 'title', 'it-IT'), 'Controlla')
  assert.equal(keyWords(ROLES[0], 'title', 'it'), 'Does the work')
})

test('panel: the draft keeps the other agents, and asks about the ones a save confirms', () => {
  const stored = view({ delegatedAgents: [{ agent: 'a1', agentTools: [], roles: ['work'], reconfirm: true }] })
  const { draft, dropped } = panelDraft(stored, choices, { agent: 'a2', role: 'check', tools: ['web_search'], connections: [], model: '', inbox: false, conversations: false, toolCalls: false })
  assert.deepEqual(draft.agents.map(a => [a.agent, a.roles]), [['a1', ['work']], ['a2', ['check']]])
  assert.deepEqual(dropped, [])
  assert.deepEqual(confirmsOthers(stored, draft, 'a2'), ['a1'])
  const taken = panelDraft(stored, choices, { agent: 'a2', role: 'work', tools: [], connections: [], toolCalls: true })
  assert.deepEqual(taken.dropped, ['a1'])
  const one = panelDraft(view({ severalAgents: false, roles: [] }), choices, { agent: 'a2', tools: [], connections: [] })
  assert.deepEqual(one.draft.agents.map(a => a.agent), ['a2'])
})

test('connections: unchanged ones are left out, changed ones are named with their purposes', () => {
  const stored = view()
  const draft = draftOf(stored, choices)
  assert.deepEqual(connectionsCall(stored, draft.connections), { binding: 'b1' })
  assert.deepEqual(draftCall('notes', stored, draft, choices, asks).connections, undefined)
  const two = [...draft.connections, { binding: 'b2', purposes: ['done'] }]
  assert.deepEqual(connectionsCall(stored, two).connections, two)
  const changes = draftChanges(stored, { ...draft, connections: [{ binding: 'b2', purposes: ['done'] }] }, choices)
  assert.deepEqual(changes.map(c => c.kind), ['binding', 'noBinding'])
  assert.equal(draftChanges(stored, { ...draft, connections: [{ binding: 'b1', purposes: ['done'] }] }, choices)[0].kind, 'purposes')
  const sent = delegationRequest(draftCall('notes', stored, { ...draft, connections: two }, choices, asks))
  assert.deepEqual(sent.body.connections, two)
  assert.deepEqual(sent.body.delegatedAgents[0].roles, ['work'])
})

test('what needs the person: every connection, and a required role with no agent', () => {
  const items = attentionItems(view({ connections: [{ binding: 'b1', purposes: [] }, { binding: 'b2', purposes: [] }], delegatedAgents: [{ agent: 'a1', agentTools: [], roles: ['check'] }] }), choices, asks)
  assert.deepEqual(items.map(i => i.kind), ['roleEmpty', 'bindingOff'])
  assert.notEqual(choiceSignature(view()), choiceSignature(view({ connections: [{ binding: 'b1', purposes: ['done'] }] })))
  assert.notEqual(choiceSignature(view()), choiceSignature(view({ delegatedAgents: [{ agent: 'a1', agentTools: ['web_search'], roles: ['check'] }] })))
})

test('undo: names the roles and connections to go back to, or does nothing', () => {
  const before = view()
  const after = view({ connections: [{ binding: 'b1', purposes: ['ask'] }, { binding: 'b2', purposes: ['done'] }] })
  const call = undoCall('notes', before, choices, after)
  assert.deepEqual(call.connections, [{ binding: 'b1', purposes: ['ask'] }])
  assert.deepEqual(call.agents[0].roles, ['work'])
  assert.equal(undoCall('notes', before, choices, before).connections, undefined)
  // A connection that carried every purpose cannot be named again.
  assert.equal(undoCall('notes', view({ connections: [{ binding: 'b1', purposes: [] }] }), choices, after), null)
})

test('undo of an agent only takes away', () => {
  const result = { undo: { changes: [{ op: 'removeAddon' }, { op: 'grant', value: 'act.send' }, { op: 'revoke', value: 'act.addons' }, { op: 'addSkill' }] } }
  assert.deepEqual(undoChanges(result).map(c => c.op), ['removeAddon', 'revoke'])
  assert.deepEqual(undoChanges(null), [])
})

test('panel: says what changed in an agent', () => {
  const was = { has: { addon: false, skills: ['a'], acts: ['act.send'] } }
  assert.deepEqual(agentDifference(was, { has: { addon: true, skills: ['b'], acts: [] } }).map(d => d.kind), ['addonAdded', 'skillAdded', 'skillRemoved', 'actRemoved'])
  assert.deepEqual(agentDifference(was, was), [{ kind: 'other' }])
  assert.deepEqual(agentDifference(was, undefined), [{ kind: 'gone' }])
})

test('addresses: the fallback of openSetup, and a bare add-on address from an add-on', () => {
  assert.equal(legacyDetailTarget(new URLSearchParams('detail=notes&setup=1&role=check'), false), '/app/addons/notes?tab=setup&setup=1&role=check')
  assert.equal(isAddonEntry('/app/addons/notes'), true)
  assert.equal(isAddonEntry('/app/addons/notes/?x=1'), true)
  assert.equal(isAddonEntry('/app/addons/notes?tab=setup'), false)
  assert.equal(isAddonEntry('/app/addons/notes?setup=1'), false)
  assert.equal(isAddonEntry('/app/addons/notes/home'), false)
  assert.equal(isAddonEntry('/app/addons'), false)
})

test('agent setup writes carry the own-session confirmation', () => {
  const r = agentSetupRequest({ op: 'apply', addonId: 'notes', agent: 'a1', revision: 'r', changes: [{ op: 'addAddon', value: 'notes' }] })
  assert.equal(r.method, 'POST')
  assert.equal(r.headers['X-LocalAI-Confirm'], 'notes')
})

test('connections: every purpose, none yet and dropped by the add-on are three things', () => {
  const every = draftOf(view({ connections: [{ binding: 'b1', purposes: [] }] }), choices).connections
  assert.deepEqual(every, [{ binding: 'b1', purposes: [], every: true }])
  assert.equal(lacksPurpose(view(), every), false)
  assert.equal(lacksPurpose(view(), [{ binding: 'b1', purposes: [] }]), true)
  // Unticking every box of such a connection is a change, never a return to it.
  const stored = view({ connections: [{ binding: 'b1', purposes: [] }] })
  assert.deepEqual(connectionsCall(stored, [{ binding: 'b1', purposes: [] }]).connections, [{ binding: 'b1', purposes: [] }])
  const retired = view({ connections: [{ binding: 'b1', purposes: [], retired: true }] })
  assert.equal(lacksPurpose(retired, draftOf(retired, choices).connections), true)
  assert.ok(attentionItems(retired, choices, asks).some(i => i.kind === 'bindingRetired'))
})

test('a save compares what the person chose, not what an agent did since', () => {
  const changed = view({ delegatedAgents: [{ agent: 'a1', agentTools: [], toolsChanged: ['web_search'], roles: ['work'] }] })
  assert.equal(chosenSignature(changed), chosenSignature(view()))
  assert.notEqual(chosenSignature(view({ delegatedAgents: [{ agent: 'a1', agentTools: [], roles: ['work'] }] })), chosenSignature(view()))
})

test('panel: an agent that may act on its own is not given the add-on by itself', () => {
  const options = changeOptions(SETUP, { has: { addon: false, skills: [], instructions: false, acts: ['act.addons'] } })
  assert.equal(options.addon.widens, true)
  assert.equal(initialTicks(options).addon, false)
  assert.equal(initialTicks(changeOptions(SETUP, AGENT), true).instructions, false)
})

test('destination grants survive purpose edits, unrelated saves and undo', () => {
  const grant = { binding: 'b1', purposes: ['ask'], default: false, channels: ['group/a', 'group/b'] }
  const stored = view({ asks: ['connector.notify'], notificationDestinations: true, connections: [grant] })
  const draft = draftOf(stored, choices)
  draft.model = 'other'
  assert.equal(draftCall('notes', stored, draft, choices, asks).connections, undefined)
  const send = () => delegationRequest(draftCall('notes', stored, draft, choices, asks)).body.connections
  draft.connections[0].purposes = ['done']
  assert.deepEqual(send(), [{ ...grant, purposes: ['done'] }])
  draft.connections[0] = { ...grant, channels: [] }
  assert.deepEqual(send(), [{ ...grant, channels: [] }])
  assert.equal(draftChanges(stored, draft, choices)[0].kind, 'destinations')
  const after = { ...stored, connections: send() }
  assert.notEqual(chosenSignature(stored), chosenSignature(after))
  assert.deepEqual(delegationRequest(undoCall('notes', stored, choices, after)).body.connections, [grant])
  draft.connections[0] = { ...grant, default: true }
  assert.equal(send()[0].default, true)
  assert.notEqual(choiceSignature(stored), choiceSignature({ ...stored, connections: send() }))
  const legacy = draftOf({ ...stored, connections: [] }, choices)
  assert.equal(legacy.connections[0].default, true)
  const reminders = draftOf({ ...stored, asks: [], reminders: true }, choices)
  assert.equal(reminders.connections[0].default, undefined)
})

test('an explicit channel works without a global chat and a matching label never replaces a missing ID', () => {
  const binding = { id: 'b1', enabled: true, channels: [{ id: 'other', label: 'lost' }] }
  const grant = { binding: 'b1', purposes: ['ask'], default: false, channels: ['lost'] }
  const stored = view({ asks: ['connector.notify'], notificationDestinations: true, bindings: [binding], connections: [grant] })
  const kinds = () => attentionItems(stored, choices, asks).map(i => i.kind)
  assert.ok(kinds().includes('channelGone'))
  assert.ok(!kinds().includes('bindingNoChat'))
  binding.channels.push({ id: 'lost', label: 'New name' })
  assert.ok(!kinds().includes('channelGone'))
  grant.default = true
  assert.ok(kinds().includes('bindingNoChat'))
})

test('default coverage needs a working chat, while each duplicate channel label keeps its own ID', () => {
  const grant = { binding: 'b1', purposes: ['ask'], default: true, channels: ['two'] }
  const stored = view({ asks: ['connector.notify'], notificationDestinations: true, connections: [grant] })
  stored.bindings[0].channels = [{ id: 'one', label: 'Garden' }, { id: 'two', label: 'Garden' }]
  const rows = destinationChoices(stored.bindings[0], grant)
  assert.notEqual(rows[0].label, rows[1].label)
  assert.deepEqual(rows.filter(c => c.selected).map(c => c.id), ['two'])
  assert.deepEqual(missingDefaults(stored, [grant]), [PURPOSES[1]])
  grant.default = false
  assert.deepEqual(missingDefaults(stored, [grant]), PURPOSES)
  grant.default = true
  stored.bindings[0].enabled = false
  assert.deepEqual(missingDefaults(stored, [grant]), PURPOSES)
})
