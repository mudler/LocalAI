import assert from 'node:assert/strict'
import { test } from 'node:test'

import { delegationRequest, toolOptions } from '../../src/addons/delegationCalls.js'
import { addedBySwitch, attentionItems, draftCall, draftChanges, draftOf, followAgent, runTools, switchTools, undoCall } from '../../src/addons/delegationModel.js'
import { panelDraft } from '../../src/addons/setupFlow.js'

const tool = (name, more = {}) => ({ name, hash: `h-${name}`, writes: true, ...more })
const tools = toolOptions([
  tool('web_search', { writes: false, defaultOn: true }),
  tool('send_mail'),
  tool('bash', { unavailable: true }),
  tool('addon__sandbox__unavailable', { standIn: true }),
])
const choices = { a1: { tools, acts: [], unavailable: false } }
const view = (agent, inheritTools = true) => ({
  inheritTools, severalAgents: true, delegatedAgents: [{ agent: 'a1', agentTools: ['bash', 'web_search'], toolsChanged: [], ...agent }],
})
const inherit = view({ toolMode: 'inherit', excludedTools: ['send_mail'] })
const asks = { agent: true }

test('the tools keep the marks of an unavailable tool and of a stand-in', () => {
  assert.equal(tools.find(t => t.name === 'bash').unavailable, true)
  assert.equal(tools.find(t => t.name === 'addon__sandbox__unavailable').standIn, true)
})

test('a run has the listed tools, or every tool but the ones switched off', () => {
  const [list] = draftOf(view({}), choices).agents
  assert.equal(list.toolMode, 'list')
  assert.deepEqual(runTools(choices.a1, list), ['bash', 'web_search'])
  const [all] = draftOf(inherit, choices).agents
  assert.deepEqual(runTools(choices.a1, all), ['bash', 'web_search'])
  assert.deepEqual(runTools(choices.a1, { ...all, excluded: [] }), ['bash', 'send_mail', 'web_search'])
})

test('the switch says what it adds before anything is saved', () => {
  const [list] = draftOf(view({}), choices).agents
  assert.deepEqual(addedBySwitch(choices.a1, list), ['send_mail'])
  const next = { ...list, ...followAgent() }
  assert.deepEqual(draftChanges(view({}), { connections: [], model: '', agents: [next], conversations: false, inbox: false, toolCalls: false }, choices),
    [{ kind: 'followsAgent', agent: 'a1' }])
})

test('switching off a tool takes it from the runs and from the direct calls', () => {
  const [row] = draftOf(inherit, choices).agents
  const off = { ...row, ...switchTools(choices.a1, row, ['web_search'], false) }
  assert.deepEqual(off.excluded, ['send_mail', 'web_search'])
  assert.deepEqual(off.agentTools, ['bash'])
  // Back on: a tool that only reads, or one that was listed, is listed again;
  // another is not, so a switch never widens what tool.call runs.
  const on = { ...off, ...switchTools(choices.a1, off, ['web_search', 'send_mail'], true, ['bash', 'web_search']) }
  assert.deepEqual(on.excluded, [])
  assert.deepEqual(on.agentTools, ['bash', 'web_search'])
})

test('a save names the mode and keeps an unavailable tool', () => {
  const draft = draftOf(inherit, choices)
  const req = delegationRequest(draftCall('notes', inherit, draft, choices, asks))
  assert.equal(req.body.toolMode, 'inherit')
  assert.deepEqual(req.body.excludedTools, ['send_mail'])
  assert.deepEqual(req.body.agentTools, ['bash', 'web_search'])
  assert.equal(req.body.agentToolHashes.bash, 'h-bash')
})

test('an add-on that does not take the mode says list only when a tool is unavailable', () => {
  const plain = view({}, false)
  const draft = draftOf(plain, choices)
  assert.equal(delegationRequest(draftCall('notes', plain, draft, choices, asks)).body.toolMode, 'list')
  const calm = { a1: { tools: tools.filter(t => !t.unavailable), acts: [], unavailable: false } }
  assert.equal(delegationRequest(draftCall('notes', plain, draftOf(plain, calm), calm, asks)).body.toolMode, undefined)
})

test('a save lists a changed tool that stays on again, but not for an agent that waits', () => {
  const changed = view({ toolMode: 'inherit', agentTools: ['web_search'], toolsChanged: ['send_mail'] })
  const draft = draftOf(changed, choices)
  assert.deepEqual(draftCall('notes', changed, draft, choices, asks).agents[0].agentTools, ['send_mail', 'web_search'])
  assert.deepEqual(draftCall('notes', changed, draft, choices, asks, new Set(['a1'])).agents[0].agentTools, ['web_search'])
})

test('an undo puts the mode and the switched off tools back', () => {
  const call = undoCall('notes', { ...inherit, delegation: 'd' }, choices)
  assert.equal(call.agents[0].toolMode, 'inherit')
  assert.deepEqual(call.agents[0].excludedTools, ['send_mail'])
  assert.equal(undoCall('notes', { ...view({}), delegation: 'd' }, choices).agents[0].toolMode, 'list')
})

test('a new agent of the panel follows its tools', () => {
  const none = { inheritTools: true, severalAgents: true, delegatedAgents: [] }
  const { draft } = panelDraft(none, {}, { agent: 'a1', tools: ['web_search'], toolMode: 'inherit', excluded: [], connections: [], model: '' })
  assert.equal(draft.agents[0].toolMode, 'inherit')
})

test('a grant that a tool of the runs needs is missed also for an inherited tool', () => {
  const read = { a1: { tools: toolOptions([tool('addon__crm__update')]), acts: [], unavailable: false } }
  const v = { ...view({ toolMode: 'inherit', agentTools: [] }), delegation: 'd' }
  assert.equal(attentionItems(v, read, { run: true }).some(i => i.kind === 'noGrant'), true)
})

test('a switch back on never lists a tool that the stored list did not have', () => {
  const [row] = draftOf(view({ toolMode: 'inherit', agentTools: ['bash'], excludedTools: ['web_search'] }), choices).agents
  // web_search is one a first choice ticks, and was not stored.
  const on = switchTools(choices.a1, row, ['web_search', 'send_mail'], true, ['bash'])
  assert.deepEqual(on.excluded, [])
  assert.deepEqual(on.agentTools, ['bash'])
})

test('choosing the mode again keeps what was switched off before', () => {
  // A version of the add-on dropped the mode: the server reads the choice as
  // a list and still names what was switched off.
  const [row] = draftOf(view({ agentTools: ['web_search'], excludedTools: ['send_mail'] }), choices).agents
  assert.equal(row.toolMode, 'list')
  assert.deepEqual(addedBySwitch(choices.a1, row), [])
  const next = { ...row, ...followAgent() }
  assert.deepEqual(next.excluded, ['send_mail'])
  assert.deepEqual(runTools(choices.a1, next), ['bash', 'web_search'])
})
