import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'
import { notifyAddress, notifyOptions, notifyLabel } from '../../src/addons/notifyChat.js'
import { attentionItems } from '../../src/addons/delegationModel.js'

const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

const calls = { set: [], read: [], failSet: false, choices: [] }
const server = await jsxServer({
  '../../../utils/api': `
    export const chatConnectorsApi = {
      kinds: async () => ({ kinds: [{ kind: 'telegram', addon: 'telegram', page: 'connect' }] }),
      notify: async (id) => { globalThis.__notify.read.push(id); return { choices: globalThis.__notify.choices } },
      setNotify: async (id, chat) => { if (globalThis.__notify.failSet) throw new Error('refused'); globalThis.__notify.set.push([id, chat]); return {} },
    }`,
  '../../ui': `
    import React from 'react'
    export const Button = ({ children, onClick, disabled, to, ...p }) => React.createElement(to ? 'a' : 'button', { onClick, disabled, href: to, ...p }, children)`,
})
globalThis.__notify = calls
const { default: NotifyChoice } = await server.ssrLoadModule('/src/components/addons/page/NotifyChoice.jsx')
test.after(() => server.close())

const mount = async (props) => {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  await act(async () => root.render(React.createElement(NotifyChoice, props)))
  await act(async () => {})
  return { el, root }
}

test('notify chat: the link opens the page of the kind on that connection and setting', () => {
  const kinds = [{ kind: 'telegram', addon: 'telegram', page: 'connect' }]
  const href = notifyAddress(kinds, { id: 'b 1', kind: 'telegram' })
  assert.match(href, /binding=b%201&notify=1$/)
  assert.equal(notifyAddress([], { id: 'b1', kind: 'telegram' }), '/app/chats/connectors', 'no running add-on: the list')
  assert.equal(notifyAddress(kinds, { kind: 'telegram' }), '/app/chats/connectors')
})

test('notify chat: the options keep the host order of sources and the label shows the name', () => {
  const out = notifyOptions([{ chat: '3', source: 'seen' }, { chat: '1', source: 'paired', name: 'Ada' }, { chat: '2', source: 'allowed' }, { source: 'allowed' }])
  assert.deepEqual(out.map(c => c.chat), ['1', '2', '3'])
  assert.equal(notifyLabel(out[0]), 'Ada (1)')
  assert.equal(notifyLabel(out[1]), '2')
})

test('notify chat: a connection with no chat stays a notice item, and one the host filled does not', () => {
  const view = (b) => ({ bindings: [b], delegation: 'd', connections: [{ binding: 'b1', purposes: [] }], delegatedAgents: [] })
  const asks = { connection: true }
  const base = { id: 'b1', kind: 'telegram', name: 'Bot', enabled: true }
  const kinds = (v) => attentionItems(v, {}, asks).map(i => i.kind)
  assert.ok(kinds({ ...view({ ...base, notifyChat: false }), connection: { binding: 'b1' }, binding: 'b1' }).includes('bindingNoChat'))
  assert.ok(!kinds({ ...view({ ...base, notifyChat: true, notifyUsing: { chat: '1', source: 'paired' } }), binding: 'b1' }).includes('bindingNoChat'))
})

test('notify chat: the notice offers the known chats and "Use this chat" sets the chosen one, with the result shown', async () => {
  calls.set = []; calls.read = []; calls.failSet = false
  calls.choices = [{ chat: '2', source: 'allowed' }, { chat: '1', source: 'paired', name: 'Ada' }]
  let done = 0
  const { el, root } = await mount({ binding: { id: 'b1', kind: 'telegram' }, onDone: () => { done += 1 } })
  assert.deepEqual(calls.read, ['b1'])
  const options = [...el.querySelectorAll('[data-testid="notify-select"] option')].map(o => o.value)
  assert.deepEqual(options, ['1', '2'], 'paired first')
  await act(async () => el.querySelector('[data-testid="notify-use"]').click())
  assert.deepEqual(calls.set, [['b1', '1']])
  assert.equal(done, 1, 'the setup is read again')
  assert.ok(el.querySelector('[data-testid="notify-result"]'))
  await act(async () => root.unmount())
})

test('notify chat: a refused choice is said and the setup is not read again; no chat known gives a link only', async () => {
  calls.set = []; calls.failSet = true
  calls.choices = [{ chat: '1', source: 'paired' }]
  let done = 0
  let m = await mount({ binding: { id: 'b1', kind: 'telegram' }, onDone: () => { done += 1 } })
  await act(async () => m.el.querySelector('[data-testid="notify-use"]').click())
  assert.equal(done, 0)
  assert.match(m.el.querySelector('[data-testid="notify-result"]').textContent, /setup\.notify\.failed/)
  await act(async () => m.root.unmount())
  calls.choices = []
  m = await mount({ binding: { id: 'b1', kind: 'telegram' } })
  assert.ok(m.el.querySelector('[data-testid="notify-none"]'))
  assert.equal(m.el.querySelector('[data-testid="notify-use"]'), null)
  assert.match(m.el.querySelector('[data-testid="notify-open"]').getAttribute('href'), /notify=1/)
  await act(async () => m.root.unmount())
})

test('notify chat: nothing is sent while the setup has unsaved changes', async () => {
  calls.set = []; calls.failSet = false
  calls.choices = [{ chat: '1', source: 'paired' }]
  const m = await mount({ binding: { id: 'b1', kind: 'telegram' }, disabled: true })
  assert.equal(m.el.querySelector('[data-testid="notify-use"]').disabled, true)
  await act(async () => m.root.unmount())
})
