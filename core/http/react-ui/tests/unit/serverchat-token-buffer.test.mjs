import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import React, { act } from 'react'
import { createServer } from 'vite'

const sleep = (ms) => new Promise(r => setTimeout(r, ms))

test('useServerChat keeps the next turn\'s text when the previous turn settles late', async t => {
  const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
  globalThis.window = dom.window
  globalThis.document = dom.window.document
  globalThis.IS_REACT_ACT_ENVIRONMENT = true
  const { createRoot } = await import('react-dom/client')
  let stream
  globalThis.EventSource = class extends EventTarget {
    constructor() { super(); stream = this }
    close() {}
    send(kind, data = {}) { this.dispatchEvent(new MessageEvent(kind, { data: JSON.stringify({ kind, ...data }) })) }
  }
  // Every read of the chat waits until the test lets it answer.
  const reads = []
  globalThis.__chatReads = reads
  const server = await createServer({ configFile: false, optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true }, plugins: [{
    name: 'chat-api', enforce: 'pre',
    resolveId(id) { if (id === '../utils/api') return '\0chat-api' },
    load(id) {
      if (id !== '\0chat-api') return undefined
      return `const held = () => new Promise(r => globalThis.__chatReads.push(r))
export const chatsApi = { list: async () => ({}), get: async () => { await held(); return { running: true } }, messages: async () => ({ messages: [] }), eventsUrl: id => id }
export const chatLoopsApi = {}, chatProjectsApi = {}`
    },
  }] })
  t.after(() => server.close())
  const { useServerChat } = await server.ssrLoadModule('/src/hooks/useServerChat.js')
  let chat
  function View() { chat = useServerChat({ seed: { id: 'a' } }); return null }
  const root = createRoot(document.querySelector('#root'))
  t.after(async () => { await act(async () => root.unmount()); dom.window.close() })
  const answerReads = async () => { await act(async () => { reads.splice(0).forEach(r => r()); await sleep(0) }) }
  await act(async () => root.render(React.createElement(View)))
  await answerReads()

  await act(async () => { stream.send('turn_start'); stream.send('text', { text: 'first' }) })
  await answerReads()
  await act(async () => sleep(80))
  assert.equal(chat.live.text, 'first')

  // The turn ends; its settle read is still on its way when the next turn
  // starts and its first words arrive.
  await act(async () => { stream.send('turn_end'); await sleep(0) })
  await act(async () => { stream.send('turn_start'); stream.send('text', { text: 'second' }) })
  // The late read of the first turn answers before the buffer flushes.
  await answerReads()
  await act(async () => sleep(80))
  assert.match(chat.live.text, /second/)

  // Pieces of both kinds inside one frame keep their order: reasoning after
  // text closes the round, so the text before it is a note, not the answer.
  await act(async () => { stream.send('text', { text: ' note' }); stream.send('reasoning', { text: 'think' }); stream.send('text', { text: 'answer' }) })
  await act(async () => sleep(80))
  assert.equal(chat.live.beats.at(-1).note, 'second note')
  assert.equal(chat.live.reasoning, 'think')
  assert.equal(chat.live.text, 'answer')
})
