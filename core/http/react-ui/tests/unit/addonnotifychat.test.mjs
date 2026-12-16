import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'
import { defaultChat, notifyAddress, notifyOptions, notifyLabel } from '../../src/addons/notifyChat.js'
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
  const out = notifyOptions([{ chat: '3', source: 'place' }, { chat: '1', source: 'paired', name: 'Ada' }, { chat: '2', source: 'allowed' }, { source: 'allowed' }])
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

test('notify chat: only a paired chat, or the one allowed chat, is preselected', () => {
  assert.equal(defaultChat([{ chat: '2', source: 'allowed' }, { chat: '1', source: 'paired' }]), '1')
  assert.equal(defaultChat([{ chat: '2', source: 'allowed' }]), '2')
  assert.equal(defaultChat([{ chat: '2', source: 'allowed' }, { chat: '3', source: 'allowed' }]), '')
  assert.equal(defaultChat([{ chat: '9', source: 'place' }]), '')
  assert.equal(defaultChat([{ chat: '9', source: 'seen' }]), '', 'a person who only wrote to the bot')
  assert.equal(defaultChat([]), '')
})

test('notify chat: the notice offers the known chats, "Use this chat" sets the chosen one, shows it, then reads the setup again', async () => {
  calls.set = []; calls.read = []; calls.failSet = false
  calls.choices = [{ chat: '2', source: 'allowed' }, { chat: '1', source: 'paired', name: 'Ada' }]
  let done = 0
  const { el, root } = await mount({ binding: { id: 'b1', kind: 'telegram' }, shownMs: 40, onDone: () => { done += 1 } })
  assert.deepEqual(calls.read, ['b1'])
  const options = [...el.querySelectorAll('[data-testid="notify-select"] option')].map(o => o.value)
  assert.deepEqual(options, ['1', '2'], 'paired first, and the paired chat is already chosen')
  await act(async () => el.querySelector('[data-testid="notify-use"]').click())
  assert.deepEqual(calls.set, [['b1', '1']])
  assert.ok(el.querySelector('[data-testid="notify-result"]'), 'the saved line is shown')
  assert.equal(done, 0, 'the setup is not read before the line was shown')
  await act(async () => { await new Promise(r => setTimeout(r, 80)) })
  assert.equal(done, 1)
  await act(async () => root.unmount())
})

test('notify chat: leaving at once still reads the setup', async () => {
  calls.set = []; calls.failSet = false
  calls.choices = [{ chat: '1', source: 'paired' }]
  let done = 0
  const { el, root } = await mount({ binding: { id: 'b1', kind: 'telegram' }, shownMs: 100000, onDone: () => { done += 1 } })
  await act(async () => el.querySelector('[data-testid="notify-use"]').click())
  await act(async () => root.unmount())
  assert.equal(done, 1)
})

test('notify chat: nobody is preselected when two chats are allowed, and the button waits for a pick', async () => {
  calls.set = []; calls.failSet = false
  calls.choices = [{ chat: '1', source: 'allowed' }, { chat: '2', source: 'allowed' }]
  const { el, root } = await mount({ binding: { id: 'b1', kind: 'telegram' }, onDone: () => {} })
  assert.equal(el.querySelector('[data-testid="notify-use"]').disabled, true)
  assert.equal(el.querySelector('[data-testid="notify-select"]').value, '')
  await act(async () => root.unmount())
})

test('notify chat: a refused choice is said in general words and nothing is read again; no chat known gives a link and a way to look again', async () => {
  calls.set = []; calls.failSet = true
  calls.choices = [{ chat: '1', source: 'paired' }]
  let done = 0
  let m = await mount({ binding: { id: 'b1', kind: 'telegram' }, onDone: () => { done += 1 } })
  await act(async () => m.el.querySelector('[data-testid="notify-use"]').click())
  assert.equal(done, 0)
  const said = m.el.querySelector('[data-testid="notify-result"]').textContent
  assert.equal(said, 'setup.notify.failed', 'the server text is not shown')
  await act(async () => m.root.unmount())
  calls.choices = []
  calls.read = []
  m = await mount({ binding: { id: 'b1', kind: 'telegram' } })
  assert.ok(m.el.querySelector('[data-testid="notify-none"]'))
  assert.equal(m.el.querySelector('[data-testid="notify-use"]'), null)
  assert.match(m.el.querySelector('[data-testid="notify-open"]').getAttribute('href'), /notify=1/)
  calls.choices = [{ chat: '1', source: 'paired' }]
  await act(async () => m.el.querySelector('[data-testid="notify-again"]').click())
  await act(async () => {})
  assert.equal(calls.read.length, 2, 'it reads the chats again')
  assert.ok(m.el.querySelector('[data-testid="notify-use"]'))
  await act(async () => m.root.unmount())
})

test('notify chat: nothing is sent and the link is off while the setup has unsaved changes', async () => {
  calls.set = []; calls.failSet = false
  calls.choices = [{ chat: '1', source: 'paired' }]
  const m = await mount({ binding: { id: 'b1', kind: 'telegram' }, disabled: true })
  assert.equal(m.el.querySelector('[data-testid="notify-use"]').disabled, true)
  assert.equal(m.el.querySelector('[data-testid="notify-open"]').getAttribute('href'), null)
  assert.equal(m.el.querySelector('[data-testid="notify-open"]').disabled, true)
  await act(async () => m.root.unmount())
})
