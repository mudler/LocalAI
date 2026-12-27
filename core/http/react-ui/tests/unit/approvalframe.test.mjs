import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'
import { rendererProps } from '../../src/addons/approval.js'

// The host's approval frame around an add-on proposal: the card inside it gets
// the resource and the arguments of the stored proposal, and the frame closes
// itself once the person's own click has settled the proposal.

const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

const state = { calls: [], answers: {}, cardProps: [] }
globalThis.__approval = state
const server = await jsxServer({
  '../utils/addonsClient': `
    export const addonsApi = {
      call: async (path, opts = {}) => {
        const s = globalThis.__approval
        s.calls.push([opts.method || 'GET', path])
        const answer = s.answers[(opts.method || 'GET') + ' ' + path]
        if (!answer) throw new Error('no answer for ' + path)
        return answer
      },
    }`,
  '../components/addons/addonState': 'export const localizedText = (app) => app && app.title',
  './slots': `
    export const rendererFor = () => (props) => { globalThis.__approval.cardProps.push(props); return null }
    export const resultText = () => ''`,
  './SlotBoundary': 'export default ({ children }) => children',
  '../utils/proposalSettled': 'export const announceProposalSettled = () => {}',
})
const { default: ApprovalFrame, DONE_CLOSE_MS } = await server.ssrLoadModule('/src/addons/ApprovalFrame.jsx')
const { RegistryContext } = await server.ssrLoadModule('/src/addons/registryContext.js')
test.after(() => server.close())

const registry = { apps: [{ id: 'books', title: 'Books' }], instances: [{ id: 'books' }] }
const proposal = (over = {}) => ({
  id: 'op-1', addonId: 'books', resourceId: 'rabc', state: 'pending', digest: 'd1', connectionName: '',
  arguments: { tool: 'document-issue', documentId: 12 }, effects: { count: 1, sample: {} },
  expiresAt: new Date(Date.now() + 300000).toISOString(), ...over,
})

async function open(p, onClose = () => {}) {
  state.calls = []
  state.cardProps = []
  state.answers = { 'GET /api/addons/proposals/op-1': p }
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  await act(async () => root.render(React.createElement(RegistryContext.Provider, { value: registry },
    React.createElement(ApprovalFrame, { addonId: 'books', proposalId: 'op-1', onClose }))))
  await act(async () => { await new Promise(r => setTimeout(r, 0)) })
  return { el, root, done: () => act(async () => root.unmount()) }
}
const byId = (el, id) => el.querySelector(`[data-testid="${id}"]`)

test('approval frame: the card gets the resource and the arguments of the stored proposal', () => {
  const props = rendererProps(proposal())
  assert.equal(props.resourceId, 'rabc')
  // The host binds the resource and stores it on the proposal, not in the
  // arguments, so the frame puts it back where a card reads it.
  assert.deepEqual(props.arguments, { tool: 'document-issue', documentId: 12, resourceId: 'rabc' })
  assert.equal(typeof props.arguments.documentId, 'number')
  // A call without a resource adds nothing.
  const none = rendererProps(proposal({ resourceId: '' }))
  assert.equal(none.resourceId, '')
  assert.deepEqual(none.arguments, { tool: 'document-issue', documentId: 12 })
  // The stored proposal is not changed.
  const p = proposal()
  rendererProps(p)
  assert.equal('resourceId' in p.arguments, false)
})

test('approval frame: the declared card receives the resource id and the document id', async () => {
  const f = await open(proposal())
  const last = state.cardProps.at(-1)
  assert.equal(last.arguments.resourceId, 'rabc')
  assert.equal(last.arguments.documentId, 12)
  assert.equal(last.resourceId, 'rabc')
  await f.done()
})

test('approval frame: after Confirm the card is gone, the outcome is said and the frame closes by itself', async () => {
  let closed = 0
  const f = await open(proposal(), () => { closed++ })
  state.answers['POST /api/addons/proposals/op-1/confirm'] = proposal({ state: 'applied' })
  // The close timer is captured, so the test does not wait for it.
  const real = globalThis.setTimeout
  const timers = []
  globalThis.setTimeout = (fn, ms, ...rest) => (ms === DONE_CLOSE_MS ? (timers.push(fn), 0) : real(fn, ms, ...rest))
  try {
    await act(async () => byId(f.el, 'approval-confirm').click())
    await act(async () => { await new Promise(r => real(r, 0)) })
    assert.equal(byId(f.el, 'approval-confirm'), null, 'the buttons are gone')
    assert.equal(byId(f.el, 'approval-body'), null, 'the card is gone')
    assert.equal(byId(f.el, 'approval-done').getAttribute('data-outcome'), 'applied')
    assert.equal(byId(f.el, 'approval-done').textContent, 'approval.done.applied')
    assert.equal(closed, 0)
    assert.equal(timers.length, 1)
    await act(async () => timers[0]())
    assert.equal(closed, 1)
    // The person can also close it at once.
    await act(async () => byId(f.el, 'approval-done-close').click())
    assert.equal(closed, 2)
  } finally {
    globalThis.setTimeout = real
  }
  await f.done()
})

test('approval frame: Cancel closes the frame the same way', async () => {
  const f = await open(proposal())
  state.answers['POST /api/addons/proposals/op-1/cancel'] = proposal({ state: 'cancelled' })
  await act(async () => byId(f.el, 'approval-cancel').click())
  await act(async () => { await new Promise(r => setTimeout(r, 0)) })
  assert.equal(byId(f.el, 'approval-done').getAttribute('data-outcome'), 'cancelled')
  await f.done()
})

test('approval frame: a proposal that was settled before the frame opened stays on screen', async () => {
  let closed = 0
  const f = await open(proposal({ state: 'applied' }), () => { closed++ })
  assert.equal(byId(f.el, 'approval-done'), null)
  assert.notEqual(byId(f.el, 'approval-body'), null)
  assert.equal(byId(f.el, 'approval-state').textContent, 'approval.states.applied')
  assert.equal(closed, 0)
  await f.done()
})
