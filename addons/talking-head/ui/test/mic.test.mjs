// The push-to-talk microphone must not stay open when the permission prompt is
// answered after the page was left.
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { React, hostUi } from '../../../internal/host-compat/test/host.mjs'

const require = createRequire(join(hostUi, 'package.json'))
const { JSDOM } = require('jsdom')
const dom = new JSDOM('<!doctype html>', { url: 'http://localhost/' })
const media = { requests: [] }
dom.window.navigator.mediaDevices = {
  getUserMedia: () => new Promise((grant) => {
    const track = { stopped: false, stop() { this.stopped = true } }
    media.requests.push({ track, grant: () => grant({ getTracks: () => [track] }) })
  }),
}
class FakeRecorder {
  constructor(stream) { this.stream = stream; this.state = 'inactive'; FakeRecorder.made.push(this) }
  start() { this.state = 'recording' }
  stop() { this.state = 'inactive'; this.onstop?.() }
}
FakeRecorder.made = []
for (const [name, value] of Object.entries({
  window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
  MediaRecorder: FakeRecorder, IS_REACT_ACT_ENVIRONMENT: true,
})) Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })
const { createRoot } = require('react-dom/client')

// The hook imports only react, which lives in the host's node_modules.
const source = readFileSync(new URL('../src/lib/useRecorder.js', import.meta.url), 'utf8')
  .replace("from 'react'", `from '${pathToFileURL(require.resolve('react')).href}'`)
const { useRecorder } = await import(`data:text/javascript,${encodeURIComponent(source)}`)

async function mount() {
  media.requests.length = 0
  FakeRecorder.made.length = 0
  const hook = {}
  const Probe = () => { Object.assign(hook, useRecorder()); return null }
  const root = createRoot(document.createElement('div'))
  await React.act(async () => root.render(React.createElement(Probe)))
  const act = (fn) => React.act(async () => { fn(); await new Promise((r) => setTimeout(r, 0)) })
  return { hook, act, unmount: () => act(() => root.unmount()) }
}

test('mic: leaving during the permission prompt releases the recorder microphone', async () => {
  const page = await mount()
  await page.act(() => { page.hook.start() })
  await page.unmount()
  await page.act(() => media.requests[0].grant())
  assert.equal(media.requests[0].track.stopped, true)
  assert.equal(FakeRecorder.made.filter((r) => r.state === 'recording').length, 0)
})

test('mic: a second start during the prompt does not leave a second microphone open', async () => {
  const page = await mount()
  await page.act(() => { page.hook.start() })
  await page.act(() => { page.hook.start() })
  for (const [i] of media.requests.entries()) await page.act(() => media.requests[i].grant())
  await page.unmount()
  assert.deepEqual(media.requests.map((r) => r.track.stopped), media.requests.map(() => true))
})
