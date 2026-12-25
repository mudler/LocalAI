// The browser checks of the storage reclaim settings must accept what the
// server accepts (core/services/reclaim/parse.go, settings.go) and refuse what
// it refuses.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  parseSize, storageFieldError, sizeConversion, reclaimSaveError, overLimit, floorBytes,
} from '../../src/utils/storageReclaim.js'
import { FIELDS, FIELD_BY_KEY, searchFields } from '../../src/utils/settingsSchema.js'

const err = (key, value) => storageFieldError(FIELD_BY_KEY[key], value)

test('storage reclaim: sizes read as the server reads them', () => {
  assert.equal(parseSize(''), 0)
  assert.equal(parseSize('200GB'), 200e9)
  assert.equal(parseSize('500 GiB'), 500 * 1024 ** 3)
  assert.equal(parseSize('1048576'), 1048576)
  assert.equal(parseSize('0'), 0)
  for (const bad of ['lots', '10%', '0.5', '1.5', '-1GB', 'GB']) assert.equal(parseSize(bad), null, bad)
})

test('storage reclaim: each field accepts and refuses what the server does', () => {
  for (const ok of ['', '10%', '0', '0%', '100%', '50GB', 'auto', 'AUTO']) assert.equal(err('reclaim_models_min_free', ok), '', ok)
  assert.equal(err('reclaim_models_min_free', '101%'), 'percent')
  assert.equal(err('reclaim_models_min_free', 'some'), 'minFree')
  for (const ok of ['', '0', '1h', '7d', '1.5d', '90m']) assert.equal(err('reclaim_outputs_ttl', ok), '', ok)
  for (const short of ['59m', '0s', '0.01d']) assert.equal(err('reclaim_outputs_ttl', short), 'ttlShort', short)
  assert.equal(err('reclaim_outputs_ttl', 'a week'), 'ttl')
  assert.equal(err('reclaim_interval', '10s'), '')
  assert.equal(err('reclaim_interval', '5s'), 'intervalShort')
  assert.equal(err('reclaim_interval', ''), 'interval')
  assert.equal(err('reclaim_models_max_size', '10%'), 'size')
})

test('storage reclaim: a conversion shows only when the UI would count it differently', () => {
  const size = FIELD_BY_KEY.reclaim_models_max_size
  assert.deepEqual(sizeConversion(size, '300GB'), { typed: '300GB', shown: '279.4 GB' })
  assert.equal(sizeConversion(size, '500GiB'), null)
  assert.equal(sizeConversion(size, ''), null)
  assert.equal(sizeConversion(size, 'lots'), null)
  assert.equal(sizeConversion(FIELD_BY_KEY.reclaim_models_min_free, '10%'), null)
  assert.equal(sizeConversion(FIELD_BY_KEY.reclaim_models_ttl, '7d'), null)
})

test('storage reclaim: a 400 names the setting it refused', () => {
  const refused = (message, status = 400) => reclaimSaveError({ status, message: `Invalid storage reclaim setting: ${message}` })
  assert.equal(refused('models ttl "5m" is too short').key, 'reclaim_models_ttl')
  assert.equal(refused('outputs max_size: invalid size "x"').key, 'reclaim_outputs_max_size')
  assert.equal(refused('reclaim_interval must be at least 10s').key, 'reclaim_interval')
  assert.equal(refused('something else').key, null)
  assert.equal(refused('models ttl', 500), null)
  assert.equal(reclaimSaveError({ status: 400, message: 'Invalid incognito' }), null)
})

test('storage reclaim: over the limit only when enabled', () => {
  const category = { enabled: true, used_bytes: 10, disk_free_bytes: 50, disk_total_bytes: 100, limits: { max_size_bytes: 9 } }
  assert.equal(overLimit(category), true)
  assert.equal(overLimit({ ...category, enabled: false }), false)
  assert.equal(overLimit({ ...category, limits: {} }), false)
  assert.equal(overLimit({ ...category, limits: { min_free_percent: 60 } }), true)
  assert.equal(floorBytes({ ...category, limits: { min_free_bytes: 7 } }), 7)
})

test('storage reclaim: the staging and policy settings are not on a frontend page', () => {
  const keys = FIELDS.map(f => f.key)
  assert.deepEqual(keys.filter(k => /^reclaim_staging_|^reclaim_.*_policy$/.test(k)), [])
  const found = searchFields('modelli', {}, f => (f.key === 'reclaim_models_enabled' ? { ...f, label: 'Elimina i modelli' } : f))
  assert.deepEqual(found.map(f => f.key), ['reclaim_models_enabled'])
})
