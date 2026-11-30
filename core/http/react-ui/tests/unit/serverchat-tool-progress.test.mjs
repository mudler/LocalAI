import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import React, { act } from 'react'
import { createServer } from 'vite'

test('useServerChat delivers progress SSE only to the active chat and call', async t => {
  const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
  globalThis.window = dom.window
  globalThis.document = dom.window.document
  globalThis.IS_REACT_ACT_ENVIRONMENT = true
  const { createRoot } = await import('react-dom/client')
  let stream
  globalThis.EventSource = class extends EventTarget {
    constructor() { super(); stream = this }
    close() {}
    send(kind, tool) { this.dispatchEvent(new MessageEvent(kind, { data: JSON.stringify({ kind, tool }) })) }
  }
  const server = await createServer({ configFile: false, optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true }, plugins: [{
    name: 'chat-api', enforce: 'pre',
    resolveId(id) { if (id === '../utils/api') return '\0chat-api' },
    load(id) { if (id === '\0chat-api') return `export const chatsApi = { list: async () => ({}), get: async () => ({running:true}), messages: async () => ({}), eventsUrl: id => id }; export const chatLoopsApi = {}, chatProjectsApi = {}` },
  }] })
  t.after(() => server.close())
  const { useServerChat } = await server.ssrLoadModule('/src/hooks/useServerChat.js')
  let chat
  function View() { chat = useServerChat({ seed: { id: 'a' } }); return null }
  const root = createRoot(document.querySelector('#root'))
  t.after(async () => { await act(async () => root.unmount()); dom.window.close() })
  await act(async () => root.render(React.createElement(View)))
  const a = { name: 'search', call_id: 'a' }, b = { name: 'search', call_id: 'b' }
  const wait = { ...a, progress: { message: 'Indexing documents', percent: 40 } }
  await act(async () => { stream.send('tool_start', a); stream.send('tool_start', b); stream.send('tool_progress', wait) })
  assert.deepEqual(chat.live.tools.map(t => t.progress), [wait.progress, undefined])
  await act(async () => stream.send('tool_progress', { ...a, progress: null }))
  assert.equal(chat.live.tools[0].progress, undefined)
  await act(async () => { stream.send('tool_end', a); stream.send('tool_progress', wait) })
  assert.equal(chat.live.tools[0].progress, undefined)
  const previous = stream
  await act(async () => chat.select('b'))
  await act(async () => { stream.send('tool_start', a); previous.send('tool_progress', wait) })
  assert.equal(chat.live.tools[0].progress, undefined)
})
