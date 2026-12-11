import test from 'node:test'
import assert from 'node:assert/strict'
import { galleryInstallSize, knownDownloadSize, planNeedsNotice, remoteInstallSize, storageLimitOf } from '../../src/utils/installStorage.js'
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
  const facts = { category: 'models', needed: 3, limit: 2, limit_kind: 'max_size' }
  const want = { category: 'models', needed: 3, limit: 2, kind: 'max_size' }
  assert.deepEqual(storageLimitOf({ storage_limit: facts }), want)
  assert.deepEqual(storageLimitOf({ storageLimit: facts }), want)
  assert.deepEqual(storageLimitOf({ status: 507, body: { error: { type: 'storage_limit', ...facts } } }), want)
  assert.equal(storageLimitOf({ error: 'checksum mismatch' }), null)
  assert.deepEqual(classifyImportJob({ processed: true, message: 'error: full', storage_limit: facts }).storageLimit, want)
})
