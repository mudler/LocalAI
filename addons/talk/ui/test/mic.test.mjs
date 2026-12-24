// The microphone must not outlive the session that asked for it: End, or
// leaving the page, while the call is still being set up must release it.
// The built page is mounted in jsdom with a fake microphone and peer.
import test from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { build } from '../build.mjs'
import { React, hostUi, makeSdk } from '../../../internal/host-compat/test/host.mjs'

const require = createRequire(join(hostUi, 'package.json'))
const { JSDOM } = require('jsdom')

const dom = new JSDOM('<!doctype html><div id="root"></div>', { url: 'http://localhost/' })
const media = { requests: [] }
dom.window.navigator.mediaDevices = {
  getUserMedia: () => new Promise((grant) => {
    const track = { stopped: false, stop() { this.stopped = true } }
    const stream = { getTracks: () => [track], getAudioTracks: () => [track] }
    media.requests.push({ track, grant: () => grant(stream) })
  }),
}
dom.window.HTMLCanvasElement.prototype.getContext = () => null
dom.window.HTMLElement.prototype.scrollTo = () => {}
const peers = []
class FakePeer {
  constructor() { this.closed = false; this.iceGatheringState = 'complete'; this.connectionState = 'new'; peers.push(this) }
  addTrack() {}
  createDataChannel() { return { readyState: 'connecting', close() {}, send() {} } }
  async createOffer() { return { type: 'offer', sdp: 'offer' } }
  async setLocalDescription(d) { this.localDescription = d }
  async setRemoteDescription() {}
  async getStats() { return new Map() }
  close() { this.closed = true }
}
for (const [name, value] of Object.entries({
  window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
  HTMLElement: dom.window.HTMLElement, Node: dom.window.Node, MutationObserver: dom.window.MutationObserver,
  RTCPeerConnection: FakePeer, ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} }, requestAnimationFrame: () => 0, cancelAnimationFrame: () => {},
  IS_REACT_ACT_ENVIRONMENT: true,
})) Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })

const { createRoot } = require('react-dom/client')
const dir = await build()
const mod = await import(pathToFileURL(join(dir, 'ui/talk.js')).href + `?t=${Date.now()}`)

const json = (body) => ({ ok: true, status: 200, headers: new Headers({ 'content-type': 'application/json' }), json: async () => body })
const settle = () => React.act(() => new Promise((r) => setTimeout(r, 10)))

async function mount() {
  media.requests.length = 0
  peers.length = 0
  const calls = []
  const { sdk } = await makeSdk({
    addonId: 'talk', pages: ['talk'],
    overrides: {
      fetch: async (url) => {
        calls.push(String(url))
        return json(String(url).includes('pipeline') ? [{ name: 'voice', vad: 'silero' }] : { sdp: 'answer' })
      },
    },
  })
  const addon = await mod.createAddon(sdk)
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  await React.act(async () => { root.render(React.createElement(addon.Component, { page: 'talk', path: '', search: '' })) })
  await settle()
  const click = async (testId) => {
    await React.act(async () => {
      container.querySelector(`[data-testid="${testId}"]`).dispatchEvent(new dom.window.MouseEvent('click', { bubbles: true }))
    })
    await settle()
  }
  const grant = async (i = 0) => {
    media.requests[i].grant()
    await settle()
  }
  const state = () => container.querySelector('[data-testid="talk-status"]').getAttribute('data-state')
  const unmount = async () => {
    await React.act(async () => root.unmount())
    container.remove()
  }
  return { click, grant, state, unmount, calls }
}

test('mic: End during the permission prompt releases the microphone granted later', async () => {
  const page = await mount()
  await page.click('talk-start')
  await page.click('talk-end')
  await page.grant()
  assert.equal(media.requests[0].track.stopped, true, 'the track is stopped')
  assert.deepEqual(peers.filter((p) => !p.closed), [], 'no peer is left open')
  assert.equal(page.calls.some((u) => u.includes('realtime/calls')), false, 'no call is offered')
  assert.equal(page.state(), 'idle')
  await page.unmount()
})

test('mic: leaving the page during the permission prompt releases the microphone', async () => {
  const page = await mount()
  await page.click('talk-start')
  await page.unmount()
  await page.grant()
  assert.equal(media.requests[0].track.stopped, true, 'the track is stopped')
  assert.deepEqual(peers.filter((p) => !p.closed), [])
})

test('mic: an ended attempt does not disturb the session started after it', async () => {
  const page = await mount()
  await page.click('talk-start')
  await page.click('talk-end')
  await page.click('talk-start')
  await page.grant(1)
  await page.grant(0)
  assert.equal(media.requests[0].track.stopped, true, 'the first microphone is released')
  assert.equal(media.requests[1].track.stopped, false, 'the new session keeps its microphone')
  assert.equal(peers.filter((p) => !p.closed).length, 1)
  await page.click('talk-end')
  assert.equal(media.requests[1].track.stopped, true)
  await page.unmount()
})
