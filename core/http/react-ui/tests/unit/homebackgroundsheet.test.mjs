import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<!doctype html><body></body>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

// The sheet is replaced by a probe that shows what it was given and lets the
// test press Apply; the store of ui.json and its save are replaced too.
globalThis.__uiData = {}
globalThis.__saved = []
globalThis.__saveResult = null
const server = await jsxServer({
  'react-i18next': 'export const useTranslation = () => ({ t: (k) => k })',
  '../wellknown/BackgroundSheet': `
    import React from 'react'
    export default function BackgroundSheet({ bgKey, value, testPrefix, onApply, onClose }) {
      return React.createElement('div', { 'data-testid': 'sheet', 'data-key': bgKey, 'data-prefix': testPrefix, 'data-value': JSON.stringify(value) },
        React.createElement('button', { 'data-testid': 'apply', onClick: () => onApply({ image: 'a/b.png', opacity: 0.4 }) }),
        React.createElement('button', { 'data-testid': 'close', onClick: onClose }))
    }`,
  '../../hooks/useWellKnown': 'export const useWellKnown = () => ({ doc: { data: globalThis.__uiData } })',
  '../../utils/saveUi': 'export const saveUi = async (values) => { globalThis.__saved.push(values); return globalThis.__saveResult }',
})
test.after(() => server.close())
const { default: HomeBackgroundSheet } = await server.ssrLoadModule('/src/components/home/HomeBackgroundSheet.jsx')

const mount = async (props) => {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  await act(async () => root.render(React.createElement(HomeBackgroundSheet, props)))
  return { el, root }
}

test('home background sheet: it edits the Home background only and starts from the kept value', async () => {
  globalThis.__uiData = { homeBackground: { video: 'v/loop.mp4' }, chatBackground: { image: 'c.png' } }
  const { el, root } = await mount({ onClose() {} })
  const sheet = el.querySelector('[data-testid="sheet"]')
  assert.equal(sheet.dataset.key, 'homeBackground')
  assert.equal(sheet.dataset.prefix, 'wk-bg')
  assert.deepEqual(JSON.parse(sheet.dataset.value), { video: 'v/loop.mp4' })
  await act(async () => root.unmount())
})

test('home background sheet: a missing or odd value opens as an empty background', async () => {
  for (const v of [undefined, 'x', [1], null]) {
    globalThis.__uiData = { homeBackground: v }
    const { el, root } = await mount({ onClose() {} })
    assert.deepEqual(JSON.parse(el.querySelector('[data-testid="sheet"]').dataset.value), {})
    await act(async () => root.unmount())
  }
})

test('home background sheet: Apply closes the sheet and saves only homeBackground', async () => {
  globalThis.__uiData = {}
  globalThis.__saved = []
  let closed = 0
  const { el, root } = await mount({ onClose: () => { closed++ } })
  await act(async () => el.querySelector('[data-testid="apply"]').click())
  assert.equal(closed, 1)
  assert.deepEqual(globalThis.__saved, [{ homeBackground: { image: 'a/b.png', opacity: 0.4 } }])
  await act(async () => root.unmount())
})

test('home background sheet: a failed save is reported once, a good one is silent', async () => {
  const errors = []
  globalThis.__saveResult = new Error('x')
  let m = await mount({ onClose() {}, onError: (s) => errors.push(s) })
  await act(async () => m.el.querySelector('[data-testid="apply"]').click())
  await act(async () => m.root.unmount())
  assert.deepEqual(errors, ['wellKnown.saveFailed'])
  globalThis.__saveResult = null
  m = await mount({ onClose() {}, onError: (s) => errors.push(s) })
  await act(async () => m.el.querySelector('[data-testid="apply"]').click())
  await act(async () => m.root.unmount())
  assert.equal(errors.length, 1)
})
