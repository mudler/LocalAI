import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { docFromWorkflow, workflowWrite } from '../../src/utils/automationGraph.js'
import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

const server = await jsxServer()
const { default: PathsPanel } = await server.ssrLoadModule('/src/components/automations/nodes/paths/Panel.jsx')
test.after(() => server.close())

const ctx = { catalog: { starts: [], agents: [], actions: [{ addon: 'crm', name: 'tag', kind: 'action' }] } }
const doc = (steps) => docFromWorkflow({ steps: [{ id: 'start', kind: 'start' }, ...steps], links: [] })

test('paths panel: an added condition with no field yet stays in the step', async () => {
  let step = { id: 'p', kind: 'paths', config: { paths: [{ id: 'a', when: [] }] } }
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  const draw = () => act(async () => root.render(React.createElement(PathsPanel, { step, fields: [], update: (p) => { step = { ...step, ...p } } })))
  await draw()
  await act(async () => el.querySelector('[data-testid="au-add-condition"]').click())
  await draw()
  assert.equal(el.querySelectorAll('[data-testid="au-condition"]').length, 1)
  await act(async () => root.unmount())
})

test('workflow write: a condition with no field is not saved', () => {
  const out = workflowWrite(doc([{ id: 'p', kind: 'paths', x: 0, y: 0, config: { paths: [{ id: 'a', when: [{ path: '', op: 'is' }, { path: ' kind ', op: 'exists' }] }] } }]), { name: 'n' }, ctx)
  assert.deepEqual(out.steps[1].config.paths[0].when, [{ path: 'kind', op: 'exists' }])
})

test('workflow write: the grant of a removed step goes, other grants stay', () => {
  const meta = { name: 'n', acts: ['act.send', 'act.addons:crm', 'act.memory'] }
  assert.deepEqual(workflowWrite(doc([]), meta, ctx).acts, ['act.memory'])
  const tool = { id: 't', kind: 'addon', x: 0, y: 0, config: { addon: 'crm', tool: 'tag' } }
  assert.deepEqual(workflowWrite(doc([tool]), meta, ctx).acts, ['act.addons:crm', 'act.memory'])
})

test('workflow write: a tool the catalog does not list keeps its grant', () => {
  const tool = { id: 't', kind: 'addon', x: 0, y: 0, config: { addon: 'crm', tool: 'tag' } }
  const unknown = { catalog: { starts: [], agents: [], actions: [] } }
  assert.deepEqual(workflowWrite(doc([tool]), { name: 'n', acts: ['act.addons:crm'] }, unknown).acts, ['act.addons:crm'])
})
