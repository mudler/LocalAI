import test from 'node:test'
import assert from 'node:assert/strict'
import { galleryInstallSize, knownDownloadSize, limitReason, planLimit, planNeedsNotice, remoteInstallSize, storageLimitOf } from '../../src/utils/installStorage.js'
import { classifyImportJob } from '../../src/utils/importJob.js'

const sized = (n) => ({ sizeBytes: n, sizeSource: 'files' })

test('install storage: only a size summed from the files is known', () => {
  assert.equal(knownDownloadSize(sized(7)), 7)
  assert.equal(knownDownloadSize({ sizeBytes: 7 }), 0)
  assert.equal(knownDownloadSize(undefined), 0)
})

test('install storage: a family is sized by the build the server selects', async () => {
  const api = { variants: async () => ({ auto_selected: 'small' }), estimate: async (id) => sized(id === 'small' ? 3 : 9) }
  assert.equal(await galleryInstallSize(api, { name: 'big', hasVariants: true, estimate: sized(9) }), 3)
  assert.equal(await galleryInstallSize(api, { name: 'big', variant: 'small' }), 3)
  assert.equal(await galleryInstallSize({ variants: async () => ({}) }, { name: 'big', hasVariants: true }), 0)
})

test('install storage: an online build is sized from its listing', () => {
  const listing = { variants: [{ file: 'a.gguf', size_bytes: 5 }] }
  assert.equal(remoteInstallSize(listing, 'a.gguf'), 5)
  assert.equal(remoteInstallSize(listing, 'b.gguf'), 0)
  assert.equal(remoteInstallSize(null, 'a.gguf'), 0)
})

test('install storage: a plan speaks only when something is deleted or does not fit', () => {
  assert.equal(planNeedsNotice({ enabled: false, sufficient: false }), false)
  assert.equal(planNeedsNotice({ enabled: true, sufficient: true, evict_total: 0 }), false)
  assert.equal(planNeedsNotice({ enabled: true, sufficient: true, evict_total: 1 }), true)
  assert.equal(planNeedsNotice({ enabled: true, sufficient: false, evict_total: 0 }), true)
})

test('install storage: a limit is read from a job, an operation or a 507', () => {
  const facts = { category: 'models', needed: 3, limit: 2, limit_kind: 'max_size', kept_bytes: 1, shortfall_bytes: 2 }
  const want = { category: 'models', needed: 3, limit: 2, kind: 'max_size', kept: 1, shortfall: 2, tooLarge: false }
  assert.deepEqual(storageLimitOf({ storage_limit: facts }), want)
  assert.deepEqual(storageLimitOf({ storageLimit: facts }), want)
  assert.deepEqual(storageLimitOf({ status: 507, body: { error: { type: 'storage_limit', ...facts } } }), want)
  assert.equal(storageLimitOf({ error: 'checksum mismatch' }), null)
  assert.deepEqual(classifyImportJob({ processed: true, message: 'error: full', storage_limit: facts }).storageLimit, want)
})

test('install storage: the reason is the one the server gave', () => {
  const base = { kind: 'max_size', limit: 20, kept: 16, shortfall: 15, tooLarge: false }
  assert.equal(limitReason(base), 'kept')
  assert.equal(limitReason({ ...base, tooLarge: true }), 'tooLarge')
  assert.equal(limitReason({ ...base, kept: 0 }), 'over')
  assert.equal(limitReason({ ...base, kind: 'min_free' }), 'minFree')
  assert.equal(limitReason({ ...base, kind: 'disk_total', tooLarge: true }), 'diskTotal')
  assert.equal(limitReason({ ...base, kind: 'free_space_after_reclaim', limit: 0 }), 'noSpace')
  // An older server or a worker that says less gets no sentence, not a guess.
  assert.equal(limitReason({ kind: 'max_size', limit: 20, kept: 0, shortfall: 0 }), '')
  assert.equal(limitReason({ kind: '', limit: 0 }), '')
  const plan = { category: 'models', incoming_bytes: 19, limit_bytes: 20, limit_kind: 'max_size', kept_bytes: 16, shortfall_bytes: 15 }
  assert.equal(limitReason(planLimit(plan)), 'kept')
})
