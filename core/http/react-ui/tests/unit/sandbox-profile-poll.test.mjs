import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import React, { act } from 'react'
import { createServer } from 'vite'
import { POLL_MS } from '../../src/utils/chatSandboxProfile.js'

// Mount the actual picker hook; only the network and passage of time are faked.
test('an acknowledged preparation stays observable beyond the former probe window; idle owners are not polled', async t => {
  const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
  globalThis.window = dom.window
  globalThis.document = dom.window.document
  globalThis.IS_REACT_ACT_ENVIRONMENT = true
  const { createRoot } = await import('react-dom/client')
  const server = await createServer({ configFile: false, optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true }, plugins: [{
    name: 'profile-api', enforce: 'pre',
    resolveId(id) { if (id === '../utils/api') return '\0profile-api' },
    load(id) { if (id === '\0profile-api') return 'export const chatSandboxProfileApi = globalThis.profileApi' },
  }] })
  t.after(() => server.close())
  let phase = 'idle', percent = 0, reads = 0
  const view = () => ({ applies: true, profile: 'media', profiles: [{ id: 'media', state: { phase, percent } }] })
  globalThis.profileApi = { get: async () => { reads++; return view() }, set: async () => view() }
  const { useChatSandboxProfile } = await server.ssrLoadModule('/src/hooks/useChatSandboxProfile.js')
  let picker
  function View() { picker = useChatSandboxProfile('chat', 0); return null }
  const root = createRoot(document.querySelector('#root'))
  t.after(async () => { await act(async () => root.unmount()); dom.window.close() })
  await act(async () => root.render(React.createElement(View)))
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const tick = () => act(async () => t.mock.timers.tick(POLL_MS))
  await tick()
  assert.equal(reads, 1, 'opening an idle picker does not start polling')
  // The owner registered the pending worker before returning the PUT.
  phase = 'pulling'
  await act(async () => picker.setProfile('media'))
  for (let i = 0; i < 5; i++) await tick() // ten seconds queued, no progress yet
  percent = 46; await tick()
  assert.equal(picker.profiles[0].state.percent, 46)
  phase = 'ready'; await tick(); await tick()
  assert.equal(reads, 8, 'normal polling stops at ready')
  phase = 'idle'
  await act(async () => picker.setProfile('media'))
  for (let i = 0; i < 8; i++) await tick()
  assert.equal(reads, 8, 'a legacy or no-op owner never promised preparation')
})
