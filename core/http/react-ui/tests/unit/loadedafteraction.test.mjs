// SPDX-License-Identifier: MIT
import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import React, { act, useState } from 'react'
import { createServer } from 'vite'

// A load is queued, not done: the page keeps reading the loaded list after an
// action, and stops once the model appears, the window closes, or the tab goes
// to the background. Mount the hook itself; only time and the reads are faked.
test('the loaded list is read after an action until the model appears', async t => {
  const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
  globalThis.window = dom.window
  globalThis.document = dom.window.document
  globalThis.IS_REACT_ACT_ENVIRONMENT = true
  // jsdom reports a prerendered document, which is the one case the poll is
  // meant to skip; a page someone is looking at is visible.
  const setHidden = hidden => {
    Object.defineProperty(document, 'hidden', { value: hidden, configurable: true })
    Object.defineProperty(document, 'visibilityState', { value: hidden ? 'hidden' : 'visible', configurable: true })
    document.dispatchEvent(new dom.window.Event('visibilitychange'))
  }
  setHidden(false)

  const { createRoot } = await import('react-dom/client')
  const server = await createServer({
    configFile: false,
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true },
  })
  t.after(() => server.close())
  const { useLoadedAfterAction, LOADED_POLL_INTERVAL_MS, LOADED_POLL_WINDOW_MS } =
    await server.ssrLoadModule('/src/hooks/useLoadedAfterAction.js')

  const props = { id: 'example-model', actedAt: 0, loaded: new Set(), appearAfter: Infinity }
  let reads = 0
  const read = async () => {
    reads++
    if (reads >= props.appearAfter) props.loaded = new Set([props.id])
  }

  // Re-read on every poll, the way useLoadedModels hands back a new Set.
  function View() {
    const [, setRead] = useState(0)
    const poll = async () => { await read(); setRead(n => n + 1) }
    useLoadedAfterAction(props.id, props.loaded, poll, props.actedAt)
    return null
  }

  const root = createRoot(document.querySelector('#root'))
  t.after(async () => { await act(async () => root.unmount()); dom.window.close() })
  t.mock.timers.enable({ apis: ['setInterval', 'Date'] })
  // Mocked time starts at the epoch; move the clock so "recently" is meaningful.
  t.mock.timers.setTime(Date.UTC(2026, 0, 1))
  const tick = (ms = LOADED_POLL_INTERVAL_MS) => act(async () => t.mock.timers.tick(ms))
  const open = async () => { await act(async () => root.render(React.createElement(View))) }

  // Nothing to watch: no action was run yet.
  await open()
  await tick(); await tick()
  assert.equal(reads, 0, 'a page that ran no action does not read the list')

  // A model that is already running needs no watching.
  props.actedAt = Date.now()
  props.loaded = new Set(['example-model'])
  await open()
  await tick(); await tick()
  assert.equal(reads, 0, 'a model already loaded is not watched')

  // No id means the page is between models: nothing to wait for.
  props.id = ''
  props.loaded = new Set()
  await open()
  await tick()
  assert.equal(reads, 0, 'a page without a model does not read the list')

  // The cold load: poll until the model shows up, then stop.
  props.id = 'example-model'
  props.actedAt = Date.now()
  props.appearAfter = 3
  await open()
  await tick()
  assert.equal(reads, 1, 'the first read comes one interval after the action')
  await tick()
  assert.equal(reads, 2)
  await tick()
  assert.equal(reads, 3, 'the read that brings the model back')
  await tick(); await tick()
  assert.equal(reads, 3, 'polling stops once the model is loaded')

  // The window: a load that never lands must not be watched forever.
  props.appearAfter = Infinity
  props.loaded = new Set()
  props.actedAt = Date.now()
  await open()
  const perWindow = Math.ceil(LOADED_POLL_WINDOW_MS / LOADED_POLL_INTERVAL_MS)
  for (let i = 0; i < perWindow + 2; i++) await tick()
  const settled = reads
  for (let i = 0; i < 3; i++) await tick()
  assert.equal(reads, settled, 'polling stops when the window closes')

  // A background tab costs nothing; coming back catches up at once.
  props.actedAt = Date.now()
  await open()
  await tick()
  const beforeHide = reads
  await act(async () => setHidden(true))
  await tick(); await tick()
  assert.equal(reads, beforeHide, 'a hidden tab does not poll')
  await act(async () => setHidden(false))
  await act(async () => {})
  assert.equal(reads, beforeHide + 1, 'becoming visible reads the list once at once')
})
