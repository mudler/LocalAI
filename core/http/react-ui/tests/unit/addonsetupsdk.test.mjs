import test from 'node:test'
import assert from 'node:assert/strict'
import * as React from 'react'
import { createHostSDK } from '../../src/addons/sdk.js'
import { addonSetupAddress, emitSetupChanged, subscribeSetup } from '../../src/addons/setupEvents.js'

function make(bindings = {}, addonId = 'helper') {
  const controller = new AbortController()
  const sdk = createHostSDK({
    addonId, generation: 1, signal: controller.signal, pages: ['home'], bindings,
    host: { React, components: {}, Icon: () => null, hooks: {}, viewer: { isAdmin: () => false, hasFeature: () => false },
      language: () => 'en', theme: { mode: () => 'light', subscribe: () => () => {} }, subscribeLanguage: () => () => {}, api: {} },
  })
  return { sdk, controller }
}

test('setup: an add-on asks to open its setup, and a host without the panel opens its details', async () => {
  const went = []
  const { sdk } = make({ navigate: (path, o) => went.push([path, o]) })
  assert.deepEqual(await sdk.delegation.openSetup({ role: 'worker' }), { opened: true, via: 'page' })
  assert.deepEqual(went, [['/app/addons?detail=helper&setup=1&role=worker', { replace: false }]])
  // At most one ask in a short time.
  assert.deepEqual(await sdk.delegation.openSetup(), { opened: false, via: 'none', reason: 'too_soon' })
  assert.equal(went.length, 1)
})

test('setup: a host with the panel shows it, and the add-on names only a role of its shape', async () => {
  const asked = []
  const { sdk } = make({ openSetup: (spec) => { asked.push(spec); return true }, navigate: () => assert.fail('no navigation') })
  assert.deepEqual(await sdk.delegation.openSetup(), { opened: true, via: 'panel' })
  assert.deepEqual(asked, [{ role: '' }])
  assert.throws(() => make().sdk.delegation.openSetup({ role: '../x' }), TypeError)
  assert.throws(() => make().sdk.delegation.openSetup({ role: 7 }), TypeError)
})

test('setup: the add-on hears that its setup changed, with nothing else, and only its own', () => {
  const { sdk, controller } = make()
  const heard = []
  sdk.delegation.onSetupChanged((...args) => heard.push(args))
  assert.equal(emitSetupChanged('other'), 0)
  assert.equal(emitSetupChanged('helper'), 1)
  assert.deepEqual(heard, [[]], 'the event carries no data')
  controller.abort()
  assert.equal(emitSetupChanged('helper'), 0, 'a withdrawn add-on hears nothing')
})

test('setup: one failing listener does not stop the others, and a stop removes only its own', () => {
  let n = 0
  const a = subscribeSetup('x', () => { throw new Error('boom') })
  const b = subscribeSetup('x', () => { n++ })
  assert.equal(emitSetupChanged('x'), 1)
  assert.equal(n, 1)
  a(); b()
  assert.equal(emitSetupChanged('x'), 0)
  assert.throws(() => addonSetupAddress('Bad'), TypeError)
})
