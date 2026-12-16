import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { deleteAutomation, isOn, setOn } from '../../src/utils/automationState.js'
import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

const server = await jsxServer({
  '../../../utils/api': `export const chatTriggersApi = {}; export const workflowsApi = {
    runs: async () => ({ runs: [{ id: 'r1', status: 'running' }] }),
    getRun: async () => ({ run: { id: 'r1', status: 'running' }, steps: [] }),
    stopRun: () => globalThis.stopRun(), eventsUrl: () => '' }`,
  './GraphCanvas': 'export default () => null',
})
const { WorkflowRuns } = await server.ssrLoadModule('/src/components/automations/editor/RunsView.jsx')
test.after(() => server.close())

test('delete automation: the workflow goes with its trigger', async () => {
  const calls = []
  const apis = { workflows: { remove: async (id) => calls.push(`w ${id}`) }, triggers: { remove: async (id) => calls.push(`t ${id}`) } }
  await deleteAutomation({ id: 't1' }, { id: 'w1' }, apis)
  await deleteAutomation({ id: 't2' }, null, apis)
  await deleteAutomation(null, { id: 'w3' }, apis)
  assert.deepEqual(calls, ['w w1', 't t1', 't t2', 'w w3'])
})

test('runs view: stopping shows busy, and a refusal is reported', async () => {
  let refuse
  let calls = 0
  globalThis.stopRun = () => { calls++; return new Promise((_, no) => { refuse = no }) }
  const toasts = []
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  await act(async () => root.render(React.createElement(WorkflowRuns, {
    workflow: { id: 'w1' }, doc: { steps: [], links: [] }, ctx: {}, runId: 'r1', onRun() {}, onRunAgain() {}, addToast: (m, tone) => toasts.push(tone),
  })))
  const stop = () => [...el.querySelectorAll('button')].find((b) => b.textContent.includes('automations.runs.stop'))
  await act(async () => stop().click())
  assert.equal(stop().getAttribute('aria-busy'), 'true')
  await act(async () => stop().click())
  await act(async () => refuse(new Error('no')))
  assert.equal(stop().getAttribute('aria-busy'), null)
  assert.deepEqual(toasts, ['error'])
  assert.equal(calls, 1)
  await act(async () => root.unmount())
})

test('on and off: an automation is on when its trigger and its workflow are', async () => {
  assert.equal(isOn({ enabled: true }, null), true)
  assert.equal(isOn({ enabled: true }, { enabled: false }), false)
  assert.equal(isOn(null, { enabled: true }), true)
  const calls = []
  const api = (p) => ({ enable: async (id) => calls.push(`${p}+${id}`), disable: async (id) => calls.push(`${p}-${id}`) })
  const apis = { workflows: api('w'), triggers: api('t') }
  await setOn({ id: 't1', enabled: true }, { id: 'w1' }, true, apis)
  await setOn({ id: 't2', enabled: false }, null, true, apis)
  await setOn({ id: 't3', enabled: true }, { id: 'w3' }, false, apis)
  await setOn(null, { id: 'w4' }, false, apis)
  assert.deepEqual(calls, ['w+w1', 't+t2', 'w-w3', 't-t3', 'w-w4'])
})
