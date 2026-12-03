import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

import { emptyDraft, setupEvent, setupProblem, triggerBody } from '../../src/utils/automationDraft.js'
import { jsxServer } from './ssrjsx.mjs'

const watched = [
  { kind: 'event', addon: 'mail', type: 'new', label: 'New', detect: 'watch', fields: [] },
  { kind: 'event', addon: 'mail', type: 'gone', label: 'Gone', detect: 'watch', fields: [] },
]
const draft = (types, does = 'ask') => ({ ...emptyDraft(), does, start: { addon: 'mail', types, setup: {} } })

const server = await jsxServer()
const { default: StartFields } = await server.ssrLoadModule('/src/components/automations/StartFields.jsx')
test.after(() => server.close())

const render = (d) => renderToStaticMarkup(React.createElement(StartFields, {
  d, set() {}, starts: watched, sources: [], folders: [], allowed: null, folderIssue: '', fields: [], describe: null,
}))

test('start fields: an agent automation takes one watched change, from a radio group', () => {
  const html = render(draft(['new']))
  assert.equal(html.match(/type="radio"[^>]*name="au-type"|name="au-type"[^>]*type="radio"/g)?.length, 2)
  assert.match(html, /chats:watch\.typeOneHelp/)
  assert.doesNotMatch(html, /chats:watch\.typesHelp/)
})

test('start fields: a reminder takes several changes, from checkboxes', () => {
  const html = render(draft([], 'remind'))
  assert.doesNotMatch(html, /name="au-type"/)
  assert.match(html, /chats:watch\.typesHelp/)
})

test('trigger body: the only watched event of an add-on is sent as the type', () => {
  const only = [watched[0]]
  const d = draft([])
  const body = triggerBody(d, { does: 'ask', name: 'n', prompt: 'p', fields: [], delivery: null, starts: only, event: setupEvent(d, only) })
  assert.equal(body.event_type, 'new')
})

test('setup problem: two changes for an agent are refused, for a reminder allowed', () => {
  const pushed = watched.map((e) => ({ ...e, detect: 'push' }))
  for (const starts of [watched, pushed]) {
    assert.deepEqual(setupProblem(draft(['new', 'gone']), starts, 'ask'), { oneType: true })
    assert.equal(setupProblem(draft(['new', 'gone'], 'remind'), starts, 'remind'), null)
  }
})
