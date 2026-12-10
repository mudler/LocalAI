import test from 'node:test'
import assert from 'node:assert/strict'
import { FIELD_BY_KEY, GROUPS, groupOf } from '../../src/utils/settingsSchema.js'

// The add-on setting has its own group, shown after the nine intent groups; the
// backend and gallery settings stay in "Backends and galleries".

test('the add-on update switch is in the Add-ons group, not in the galleries group', () => {
  assert.equal(FIELD_BY_KEY.auto_upgrade_addons.group, 'addons')
  assert.equal(groupOf('addons').label, 'Add-ons')
  assert.ok(!GROUPS.some(g => g.id === 'addons'), 'the Add-ons group is drawn by the page, after GROUPS')
})

test('the concurrency limits stay in Backends and galleries', () => {
  for (const key of ['max_concurrent_backend_operations', 'max_concurrent_model_operations', 'auto_upgrade_backends']) {
    assert.equal(FIELD_BY_KEY[key].group, 'backends', key)
  }
  assert.equal(FIELD_BY_KEY.max_concurrent_backend_operations.kind, 'int')
})
