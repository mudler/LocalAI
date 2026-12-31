import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

const dom = new JSDOM('<div></div>')
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

test.after(() => dom.window.close())

// Replace only the hook's HTTP client so the test needs no dev server.
const hookURL = new URL('../../src/hooks/useModelSizes.js', import.meta.url).href
const apiStub = 'export const modelsApi = { estimate: (...args) => globalThis.estimateModelSize(...args) }'
const loader = registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === '../utils/api' && context.parentURL === hookURL) {
      return { url: `data:text/javascript,${encodeURIComponent(apiStub)}`, shortCircuit: true }
    }
    return nextResolve(specifier, context)
  },
})
const { useModelSizes, rememberSize } = await import(hookURL).finally(() => loader.deregister())

async function openSizeView(id) {
  const node = document.createElement('div')
  const root = createRoot(node)
  function Size() {
    return useModelSizes([id])[id] ?? 'unknown'
  }
  await act(async () => root.render(React.createElement(Size)))
  return {
    read: () => node.textContent,
    close: () => act(async () => root.unmount()),
  }
}

test('a new view receives a size requested before it was mounted', async () => {
  const id = 'shared-model'
  const calls = []
  const estimate = Promise.withResolvers()
  globalThis.estimateModelSize = (model) => {
    calls.push(model)
    return estimate.promise
  }

  const first = await openSizeView(id)
  await first.close()
  const second = await openSizeView(id)
  try {
    assert.equal(second.read(), 'unknown')
    await act(async () => estimate.resolve({ sizeBytes: 8_000_000_000 }))
    assert.deepEqual(calls, [id])
    assert.equal(second.read(), '8000000000')
  } finally {
    await second.close()
  }
})

test('an open view receives a size learned by another part of the page', async () => {
  const id = 'gallery-model'
  globalThis.estimateModelSize = async () => ({ sizeBytes: 0 })
  const view = await openSizeView(id)
  try {
    assert.equal(view.read(), 'unknown')
    await act(async () => rememberSize(id, 4_000_000_000))
    assert.equal(view.read(), '4000000000')
  } finally {
    await view.close()
  }
})
