import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

const server = await jsxServer({
  '../../utils/api': 'export const chatApprovalsApi = { approve: async () => {}, reject: async () => {} }',
})
const { default: ApprovalsWaiting } = await server.ssrLoadModule('/src/components/inbox/ApprovalsWaiting.jsx')
test.after(() => server.close())

test('approvals: a receipt stays until the list reads again after the answer', async () => {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  const draw = (items, reads) => act(async () => root.render(React.createElement(ApprovalsWaiting, { approvals: { items, reads, off: false, refresh() {} } })))
  const receipts = () => el.querySelectorAll('[data-testid="inbox-approval-receipt"]').length
  const ask = { id: 'a1', can_answer: true, inputs: {}, workflow_name: 'w', step_id: 's' }
  await draw([ask], 1)
  await act(async () => el.querySelector('[data-testid="inbox-approval-approve"]').click())
  assert.equal(receipts(), 1)
  await draw([], 2) // the read that the answer asks for
  assert.equal(receipts(), 1)
  await draw([], 3)
  assert.equal(receipts(), 0)
  await act(async () => root.unmount())
})
