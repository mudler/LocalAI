// SPDX-License-Identifier: MIT
// The prompt box of the chat and home composers is resizable: the height the
// user drags it to is kept in localStorage and restored on the next visit
// (hooks/useResizablePrompt.js). These tests cover the store side of that:
// what is remembered, what is restored, and what the watcher stores when the
// browsers report a new height of the box.
import test from 'node:test'
import assert from 'node:assert/strict'
import { JSDOM } from 'jsdom'
import React, { act } from 'react'

const dom = new JSDOM('<div id="root"></div>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

const { rememberPromptHeight, promptHeight, promptHeightStyle, usePromptResize } =
  await import('../../src/hooks/useResizablePrompt.js')

const stored = () => window.localStorage.getItem('localai.ui.composerHeight')

test('a remembered height is a rounded pixel value at or above the minimum', () => {
  rememberPromptHeight('312.6px')
  assert.equal(stored(), '313px')
  rememberPromptHeight('12px')
  assert.equal(stored(), '52px')
  rememberPromptHeight('')
  assert.equal(stored(), '52px')
  rememberPromptHeight('tall')
  assert.equal(stored(), '52px')
})

test('the restored height is the stored one, or nothing when there is none', () => {
  window.localStorage.removeItem('localai.ui.composerHeight')
  assert.equal(promptHeight(), null)
  assert.deepEqual(promptHeightStyle(), {})
  rememberPromptHeight('240px')
  assert.equal(promptHeight(), '240px')
  assert.deepEqual(promptHeightStyle(), { height: '240px' })
})

test('a broken stored value restores nothing', () => {
  window.localStorage.setItem('localai.ui.composerHeight', 'not a height')
  assert.equal(promptHeight(), null)
  window.localStorage.setItem('localai.ui.composerHeight', '-4px')
  assert.equal(promptHeight(), null)
})

test('the watcher stores the height the user drags the box to', async () => {
  window.localStorage.removeItem('localai.ui.composerHeight')
  let fire = null
  const observers = []
  class FakeResizeObserver {
    constructor(cb) { observers.push(this); fire = cb }
    observe() {}
    disconnect() { this.disconnected = true }
  }
  globalThis.ResizeObserver = FakeResizeObserver

  const el = { style: { height: '' }, rect: 120 }
  el.getBoundingClientRect = () => ({ height: el.rect })
  const ref = { current: el }

  function Harness() { usePromptResize(ref); return null }
  const root = createRoot(document.getElementById('root'))
  await act(async () => root.render(React.createElement(Harness)))

  assert.equal(observers.length, 1)
  // The layout resizes the box (another min-height, a larger font) and leaves
  // the inline height alone: nothing is stored.
  el.rect = 88
  await act(async () => fire())
  assert.equal(stored(), null)
  // A drag of the resize handle writes the inline height.
  el.style.height = '300px'
  await act(async () => fire())
  assert.equal(stored(), '300px')
  // A later layout change does not replace the choice of the user, even after
  // the store changed in another composer.
  rememberPromptHeight('200px')
  await act(async () => fire())
  assert.equal(stored(), '200px')
  el.style.height = '180px'
  await act(async () => fire())
  assert.equal(stored(), '180px')

  await act(async () => root.unmount())
  assert.equal(observers[0].disconnected, true)
  delete globalThis.ResizeObserver
})

test('without a ResizeObserver the hook mounts and unmounts without storing', async () => {
  window.localStorage.removeItem('localai.ui.composerHeight')
  function Harness() { usePromptResize({ current: null }); return null }
  const root = createRoot(document.getElementById('root'))
  await act(async () => root.render(React.createElement(Harness)))
  await act(async () => root.unmount())
  assert.equal(stored(), null)
})