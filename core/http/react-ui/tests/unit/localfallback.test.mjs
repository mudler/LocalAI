import assert from 'node:assert/strict'
import test from 'node:test'
import { FIELD_BY_KEY, isChanged } from '../../src/utils/settingsSchema.js'

// local_inference acts only on a distributed frontend. Settings.jsx leaves a
// `cluster` field out on a single install, where the server ignores the value.
test('the local fallback is a setting of a distributed frontend only', () => {
  const f = FIELD_BY_KEY.local_inference
  assert.equal(f.cluster, true)
  assert.deepEqual(f.options, ['disabled', 'auto'])
  assert.equal(f.default, 'disabled')
})

test('the local fallback is unchanged until an admin chooses a value', () => {
  const f = FIELD_BY_KEY.local_inference
  assert.equal(isChanged(f, { local_inference: 'disabled' }), false)
  assert.equal(isChanged(f, { local_inference: 'auto' }), true)
})
