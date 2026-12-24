// The record tab of Audio Transform must give the microphone back once the
// recording is over, and when the person goes to the upload tab instead.
import test from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { build } from '../build.mjs'
import { React, hostUi, makeSdk } from '../../../internal/host-compat/test/host.mjs'

const require = createRequire(join(hostUi, 'package.json'))
const { JSDOM } = require('jsdom')
const dom = new JSDOM('<!doctype html>', { url: 'http://localhost/' })
dom.window.HTMLElement.prototype.scrollTo = () => {}
const Observer = class { observe() {} unobserve() {} disconnect() {} }
for (const [name, value] of Object.entries({
  window: dom.window, document: dom.window.document, navigator: dom.window.navigator,
  HTMLElement: dom.window.HTMLElement, Node: dom.window.Node, MutationObserver: dom.window.MutationObserver,
  ResizeObserver: Observer, IntersectionObserver: Observer,
  requestAnimationFrame: () => 0, cancelAnimationFrame: () => {}, IS_REACT_ACT_ENVIRONMENT: true,
})) Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })
const { createRoot } = require('react-dom/client')

const dir = await build()
const mod = await import(pathToFileURL(join(dir, 'ui/studio.js')).href + `?t=${Date.now()}`)

test('mic: Audio Transform releases the microphone after recording and on leaving the tab', async () => {
  let releases = 0
  const capture = {
    supported: true, active: false, recording: false, error: null, elapsed: 0,
    start: async () => {}, stop: () => { releases++ },
    startRecording: () => Promise.resolve({ blob: new Blob(['x']) }), stopRecording() {},
  }
  const json = { ok: true, status: 200, headers: new Headers({ 'content-type': 'application/json' }), json: async () => ({}) }
  const { sdk } = await makeSdk({
    addonId: 'studio', pages: ['studio'],
    overrides: { fetch: async () => json },
  })
  const addon = await mod.createAddon(Object.freeze({ ...sdk, hooks: Object.freeze({ ...sdk.hooks, useMediaCapture: () => capture }) }))
  const container = document.createElement('div')
  document.body.appendChild(container)
  const root = createRoot(container)
  const settle = () => new Promise((r) => setTimeout(r, 20))
  await React.act(async () => { root.render(React.createElement(addon.Component, { page: 'studio', path: 'transform', search: '' })); await settle() })
  const click = (words) => React.act(async () => {
    const button = [...container.querySelectorAll('button')].find((b) => b.textContent.trim() === words)
    assert.ok(button, `no "${words}" button`)
    button.click()
    await settle()
  })
  await click('Record')
  releases = 0
  await click('Start recording')
  assert.equal(releases, 1, 'released when the recording is done')
  await click('Upload')
  assert.equal(releases, 2, 'released when the upload tab is chosen')
  await React.act(async () => root.unmount())
})
