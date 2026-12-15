import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { jsxServer } from './ssrjsx.mjs'
import { asksFor } from '../../src/addons/delegationCalls.js'

const server = await jsxServer({
  '../../ui': `
    import React from 'react'
    const box = ({ children, label }) => React.createElement('span', null, label, children)
    export const Button = box, Callout = box, LoadError = box, SkeletonRows = box, StatusChip = box, Tag = box, Switch = box
    export const EmptyState = ({ title, body }) => React.createElement('span', null, title, body)`,
  '../../Icon': 'export default () => null',
  '../../Dialog': 'export default () => null',
  '../page/ToolPicker': 'export default () => null',
  '../page/SetupTab': 'export const Choice = () => null',
  '../../../utils/addonsClient': 'export const hostGrantsApi = {}',
  '../HostAccessCard': 'export default () => null',
  '../errors': 'export const describeError = () => "", lockWords = () => ""',
})
const { allowedLines } = await server.ssrLoadModule('/src/components/addons/page/words.js')
const { default: PermissionsTab } = await server.ssrLoadModule('/src/components/addons/page/PermissionsTab.jsx')
const { default: ConnectionsSection } = await server.ssrLoadModule('/src/components/addons/page/ConnectionsSection.jsx')
const { ReachStep, ReviewStep } = await server.ssrLoadModule('/src/components/addons/panel/steps.jsx')
test.after(() => server.close())

const t = (k) => k
const view = (over = {}) => ({
  delegation: 'd', binding: 'b1', connections: [{ binding: 'b1', purposes: [] }], inbox: true,
  bindings: [{ id: 'b1', kind: 'telegram', name: 'Bot', enabled: true }], delegatedAgents: [], ...over,
})
const lines = (v, asks) => Object.fromEntries(allowedLines({ view: v, choices: {}, asks }, { id: 'notes' }, t, 'en').map(l => [l.id, l]))
const permissions = (v, asks) => {
  const html = renderToStaticMarkup(React.createElement(PermissionsTab, {
    app: { id: 'notes' }, setup: { view: v, asks, status: 'ready', anyAsk: true }, isAdmin: false,
  }))
  return Object.fromEntries([...html.matchAll(/<li [^>]*data-permission="(\w+)" data-on="(\w+)">(.*?)<\/li>/g)].map(m => [m[1], { on: m[2], html: m[3] }]))
}

test('reminder words: an add-on that only reminds is said to send nothing itself', () => {
  const asks = asksFor([], true)
  const rail = lines(view(), asks)
  assert.equal(rail.binding.title, 'rail.reminders')
  assert.equal(rail.binding.text, 'Bot')
  assert.equal(rail.inbox.title, 'rail.inboxReminders')
  const rows = permissions(view(), asks)
  assert.match(rows.binding.html, /permissions\.reminders.*permissions\.allowed/)
  assert.match(rows.inbox.html, /rail\.inboxReminders.*permissions\.allowed/)
})

test('reminder words: a choice for reminders only is not shown as given to the add-on', () => {
  const asks = asksFor(['connector.notify', 'inbox.post'], true)
  const rail = lines(view({ inboxRemindersOnly: true, connectionsRemindersOnly: true }), asks)
  assert.equal(rail.binding.title, 'rail.reminders')
  assert.equal(rail.binding.text, 'Bot. rail.remindersOnly')
  assert.equal(rail.inbox.title, 'rail.inboxReminders')
  assert.equal(rail.inbox.text, 'rail.remindersOnly')
  const rows = permissions(view({ inboxRemindersOnly: true, connectionsRemindersOnly: true }), asks)
  for (const row of [rows.binding, rows.inbox]) {
    assert.equal(row.on, 'false')
    assert.match(row.html, /rail\.remindersOnly.*permissions\.remindersOnly/)
    assert.doesNotMatch(row.html, /permissions\.allowed|permissions\.message|rail\.inbox"/)
  }
})

test('reminder words: the inbox and the connections are marked apart', () => {
  // Each time the add-on holds one of the two and the other waits for a save.
  const asks = asksFor(['connector.notify', 'inbox.post'], true)
  const inbox = view({ connectionsRemindersOnly: true })
  assert.equal(lines(inbox, asks).inbox.title, 'rail.inbox')
  assert.equal(lines(inbox, asks).binding.text, 'Bot. rail.remindersOnly')
  assert.equal(permissions(inbox, asks).inbox.on, 'true')
  assert.equal(permissions(inbox, asks).binding.on, 'false')
  const connection = view({ inboxRemindersOnly: true })
  assert.equal(lines(connection, asks).binding.title, 'rail.messages')
  assert.equal(lines(connection, asks).inbox.text, 'rail.remindersOnly')
  assert.equal(permissions(connection, asks).binding.on, 'true')
  assert.equal(permissions(connection, asks).inbox.on, 'false')
})

test('reminder words: an add-on that sends messages keeps its words', () => {
  const asks = asksFor(['connector.notify', 'inbox.post'])
  const rail = lines(view(), asks)
  assert.equal(rail.binding.title, 'rail.messages')
  assert.equal(rail.inbox.title, 'rail.inbox')
  const rows = permissions(view(), asks)
  assert.match(rows.binding.html, /permissions\.message.*permissions\.allowed/)
  assert.equal(rows.inbox.on, 'true')
})

// What the setup page and the setup panel say about connections and the inbox
// when none is chosen.
const setupWords = (asks) => {
  const empty = view({ bindings: [], binding: '', connections: [] })
  const reach = { connections: [], inbox: true, model: '' }
  const html = (component, props) => renderToStaticMarkup(React.createElement(component, props))
  return [
    html(ConnectionsSection, { setup: { view: empty, draft: reach, asks } }),
    html(ConnectionsSection, { setup: { view: view(), draft: reach, asks } }),
    html(ReachStep, { panel: { view: empty, reach, asks, models: [] } }),
    html(ReviewStep, { app: { id: 'notes' }, panel: { view: empty, reach, asks, planned: { dropped: [], draft: { agents: [] } }, steps: ['reach'], data: {}, changes: [], delegationChanges: [], others: [] } }),
  ].join(' ')
}

test('reminder words: the setup says that LocalAI sends the reminders', () => {
  const html = setupWords(asksFor([], true))
  assert.match(html, /setup\.connection\.noneBodyReminders/)
  assert.match(html, /setup\.connection\.notChosenReminders/)
  assert.match(html, /rail\.inboxReminders/)
  assert.doesNotMatch(html, /connection\.noneBody(?!Reminders)|connection\.notChosen(?!Reminders)|rail\.inbox(?!Reminders)/)
  const sends = setupWords(asksFor(['connector.notify', 'inbox.post'], true))
  assert.doesNotMatch(sends, /noneBodyReminders|notChosenReminders|rail\.inboxReminders/)
})
