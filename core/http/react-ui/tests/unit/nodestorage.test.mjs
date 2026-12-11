// The Storage tab of a worker: what is a draft, what a save leaves, and how
// the answer of a run is read (core/services/nodes/worker_storage.go).
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  afterSave, categoryOf, draftErrors, hasOverride, keptCode, overrideRows, planOfRun, textIdOf, withDraft,
} from '../../src/utils/nodeStorage.js'

const state = { settings: { enabled: { value: true, source: 'default' }, max_size: { value: '', source: 'default' }, ttl: { value: '6h', source: 'flag' } } }

test('worker storage: a value equal to the one in force is no draft', () => {
  assert.deepEqual(withDraft({}, state, 'max_size', '10GB'), { max_size: '10GB' })
  assert.deepEqual(withDraft({ max_size: '10GB', ttl: '1d' }, state, 'max_size', ''), { ttl: '1d' })
  assert.deepEqual(withDraft({}, state, 'enabled', false), { enabled: false })
  assert.deepEqual(withDraft({ enabled: false }, state, 'enabled', true), {})
})

test('worker storage: a field typed again while the save ran stays a draft', () => {
  assert.deepEqual(afterSave({ max_size: '20GB', ttl: '1d', min_free: '5%' }, { max_size: '10GB', ttl: '1d' }), { max_size: '20GB', min_free: '5%' })
})

test('worker storage: drafts are checked as the server checks them', () => {
  assert.deepEqual(draftErrors({ enabled: false, max_size: '200GB', min_free: '10%', ttl: '0' }), {})
  assert.deepEqual(draftErrors({ max_size: 'big', min_free: '200%', ttl: '5m' }), { max_size: 'size', min_free: 'percent', ttl: 'ttlShort' })
})

test('worker storage: only what is stored is listed as set here', () => {
  const override = { revision: 3, models: { max_size: '', enabled: false }, staging: null }
  assert.deepEqual(overrideRows(override), [
    { category: 'models', key: 'enabled', value: false },
    { category: 'models', key: 'max_size', value: '' },
  ])
  assert.equal(hasOverride(override, 'models'), true)
  assert.equal(hasOverride(override, 'staging'), false)
  assert.equal(hasOverride({ revision: 1 }, 'models'), false)
})

test('worker storage: a category reads like one of Settings', () => {
  assert.equal(categoryOf({ settings: { enabled: { value: false } }, used_bytes: 1 }).enabled, false)
  assert.equal(categoryOf({ settings: { enabled: { value: true } } }).enabled, true)
  assert.equal(textIdOf('models'), 'staged')
  assert.equal(textIdOf('staging'), 'staging')
})

test('worker storage: a run that got no answer is told apart from a preview that got none', () => {
  const silent = { supported: true, reachable: false, reason: 'unreachable', message: 'the node is offline' }
  assert.throws(() => planOfRun(silent, true), e => e.code === 'unreachable' && e.message === 'the node is offline')
  assert.throws(() => planOfRun(silent, false), e => e.code === 'unknown_outcome')
  assert.throws(() => planOfRun({ supported: false, reachable: false }, true), e => e.code === 'unsupported')
})

test('worker storage: only a reason that stops a delete is a block', () => {
  const run = (reason) => planOfRun({ supported: true, reachable: true, reason, message: 'm', plan: { enabled: true } }, true)
  assert.deepEqual(run('shared_directory').block, { code: 'shared_directory', message: 'm' })
  assert.equal(run('disabled').block, null)
  assert.equal(run(undefined).block, null)
  assert.deepEqual(run(undefined).protected, [])
})

test('worker storage: no model reads as deletable while the category deletes nothing', () => {
  assert.equal(keptCode({}, {}), '')
  assert.equal(keptCode({ unavailable_reason: 'disabled' }, {}), 'off')
  assert.equal(keptCode({ unavailable_reason: 'shared_directory' }, {}), 'blocked')
  assert.equal(keptCode({ unavailable_reason: 'disabled' }, { protected_reason: 'pinned' }), 'pinned')
})
