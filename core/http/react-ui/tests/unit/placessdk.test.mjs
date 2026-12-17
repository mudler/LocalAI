import test from 'node:test'
import assert from 'node:assert/strict'
import * as React from 'react'
import { createHostSDK } from '../../src/addons/sdk.js'

function make(bindings = {}) {
  const controller = new AbortController()
  const sdk = createHostSDK({
    addonId: 'helper', generation: 1, signal: controller.signal, pages: ['home'], bindings,
    host: { React, components: {}, Icon: () => null, hooks: {}, viewer: { isAdmin: () => false, hasFeature: () => false },
      language: () => 'en', theme: { mode: () => 'light', subscribe: () => () => {} }, subscribeLanguage: () => () => {}, api: {} },
  })
  return { sdk, controller }
}

test('places: an add-on only opens the picker, and reads what the person confirmed', async () => {
  const asked = []
  const picked = [{ connectionId: 'c', destinationId: 'd', name: '#ops · Bot A' }]
  const { sdk } = make({ pickPlace: (spec) => { asked.push(spec); return picked } })
  assert.equal(typeof sdk.delegation.pickPlace, 'function')
  assert.deepEqual(await sdk.delegation.pickPlace({ resourceId: 'board-1', multiple: true, grant: 'x' }), picked)
  assert.deepEqual(asked, [{ purposes: [], resourceId: 'board-1', current: [], multiple: true, inbox: false }])
  assert.deepEqual(Object.keys(sdk.delegation).sort(), ['onSetupChanged', 'openSetup', 'pickPlace'])
})

test('places: cancel is null, a host without the picker refuses, and a withdrawn add-on cannot ask', async () => {
  assert.equal(await make({ pickPlace: () => null }).sdk.delegation.pickPlace(), null)
  await assert.rejects(make().sdk.delegation.pickPlace(), /cannot choose places/)
  const { sdk, controller } = make({ pickPlace: () => assert.fail('not asked') })
  controller.abort()
  assert.throws(() => sdk.delegation.pickPlace())
})
