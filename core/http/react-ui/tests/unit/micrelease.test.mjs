// A microphone or camera asked for by a page must not stay open when the
// permission prompt is answered after the page gave up on it.
import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<div></div>', { url: 'http://localhost/' })
const media = { requests: [] }
dom.window.navigator.mediaDevices = {
  getUserMedia: () => new Promise((grant) => {
    const track = { stopped: false, stop() { this.stopped = true } }
    media.requests.push({ track, grant: () => grant({ getTracks: () => [track] }) })
  }),
}
class FakeRecorder {
  constructor(stream) { this.stream = stream; this.state = 'inactive' }
  start() { this.state = 'recording' }
  stop() { this.state = 'inactive'; this.onstop?.() }
}
for (const [name, value] of Object.entries({
  window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
  MediaRecorder: FakeRecorder, IS_REACT_ACT_ENVIRONMENT: true,
})) Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })
const { createRoot } = await import('react-dom/client')

const server = await jsxServer({
  '../../hooks/useModels': "export const useModels = () => ({ models: [{ id: 'whisper' }] })",
  '../../utils/api': 'export const audioApi = {}; export const fileToBase64 = async () => ""',
  '../ui': `
    import React from 'react'
    export const Button = ({ children, onClick }) => React.createElement('button', { onClick }, children)
    export const TabPanel = ({ children }) => React.createElement('div', null, children)
    export const Tabs = ({ items, onChange }) => React.createElement('div', null,
      items.map((i) => React.createElement('button', { key: i.id, 'data-tab': i.id, onClick: () => onChange(i.id) }, i.label)))`,
})
test.after(() => server.close())
const { useMediaCapture } = await server.ssrLoadModule('/src/hooks/useMediaCapture.js')
const { default: DictateButton } = await server.ssrLoadModule('/src/components/home/DictateButton.jsx')
const { default: MediaInput } = await server.ssrLoadModule('/src/components/biometrics/MediaInput.jsx')

const tick = () => new Promise((r) => setTimeout(r, 0))
const run = (fn) => act(async () => { fn(); await tick() })
const grantAll = async () => { for (const r of [...media.requests]) await run(r.grant) }
const stopped = () => media.requests.map((r) => r.track.stopped)

async function mount(element) {
  media.requests.length = 0
  const el = document.createElement('div')
  const root = createRoot(el)
  await run(() => root.render(element))
  return { el, unmount: () => run(() => root.unmount()) }
}

async function capture() {
  const hook = {}
  const Probe = () => { Object.assign(hook, useMediaCapture('audio')); return null }
  const page = await mount(React.createElement(Probe))
  return { ...page, hook }
}

test('mic release: capture, leaving during the permission prompt', async () => {
  const page = await capture()
  await run(() => { page.hook.start() })
  await page.unmount()
  await grantAll()
  assert.deepEqual(stopped(), [true])
})

test('mic release: capture, stop during the permission prompt', async () => {
  const page = await capture()
  await run(() => { page.hook.start() })
  await run(() => page.hook.stop())
  await grantAll()
  assert.deepEqual(stopped(), [true])
  assert.equal(page.hook.active, false)
  await page.unmount()
})

test('mic release: capture, a second start keeps one stream only', async () => {
  const page = await capture()
  await run(() => { page.hook.start() })
  await run(() => { page.hook.start() })
  await grantAll()
  assert.deepEqual(stopped(), [true, false])
  await page.unmount()
  assert.deepEqual(stopped(), [true, true])
})

test('mic release: media input, another tab chosen during the permission prompt', async () => {
  const page = await mount(React.createElement(MediaInput, { mode: 'audio', onChange() {} }))
  const click = (match) => run(() => [...page.el.querySelectorAll('button')].find(match).click())
  await click((b) => b.dataset.tab === 'live')
  await click((b) => b.textContent === 'Enable microphone')
  await click((b) => b.dataset.tab === 'file')
  await grantAll()
  assert.deepEqual(stopped(), [true])
  await page.unmount()
})

test('mic release: dictation, leaving during the permission prompt', async () => {
  const page = await mount(React.createElement(DictateButton, { onText() {} }))
  await run(() => page.el.querySelector('button').click())
  await page.unmount()
  await grantAll()
  assert.deepEqual(stopped(), [true])
})

test('mic release: dictation asks for one microphone while the prompt is open', async () => {
  const page = await mount(React.createElement(DictateButton, { onText() {} }))
  await run(() => page.el.querySelector('button').click())
  await run(() => page.el.querySelector('button').click())
  assert.equal(media.requests.length, 1)
  await grantAll()
  await page.unmount()
  assert.deepEqual(stopped(), [true])
})
