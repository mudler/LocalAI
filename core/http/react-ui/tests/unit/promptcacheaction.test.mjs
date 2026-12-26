import { test } from 'node:test'
import assert from 'node:assert/strict'
import { formatBytesUp, promptCacheBannerTitle, reclaimCause, reclaimCauseLine } from '../../src/utils/promptCache.js'
import { lowMarkPatch, lowMarkSource, lowMarkWaiting } from '../../src/utils/nodePromptCache.js'
import { openAncestors, revealById } from '../../src/utils/reveal.js'

const GIB = 1024 ** 3
const paused = (extra = {}) => ({ state: 'paused_low_disk', free_bytes: 8.65 * GIB, low_watermark_bytes: 10 * GIB, ...extra })

test('the shortfall is rounded up, so freeing it is enough', () => {
  assert.equal(formatBytesUp(1.31 * GIB), '1.4 GB')
  assert.equal(formatBytesUp(2 * GIB), '2 GB')
  assert.equal(formatBytesUp(0), '0 B')
})

test('the banner title leads with the action, the number and the node', () => {
  assert.equal(promptCacheBannerTitle(paused(), 'worker-1'), 'Free 1.4 GB on worker-1: disk prompt cache paused')
  assert.equal(promptCacheBannerTitle(paused({ state: 'disabled_disk_full' }), ''), 'Free 1.4 GB on this server: disk prompt cache off')
  assert.equal(promptCacheBannerTitle(paused({ free_bytes: 10 * GIB }), 'worker-1'), 'The disk prompt cache is paused: low disk space')
})

test('each cause of not freeing the space has its own code and words', () => {
  const on = { on: true }
  assert.equal(reclaimCause(paused(), { on: false }), 'off')
  assert.equal(reclaimCause(paused(), { on: true, dry_run: true }), 'dry_run')
  assert.equal(reclaimCause(paused(), on), 'no_report')
  assert.equal(reclaimCause(paused({ reclaimed: { files: 0, failed: 1 } }), on), 'failed')
  assert.equal(reclaimCause(paused({ reclaimed: { files: 0 } }), on), 'nothing')
  assert.equal(reclaimCause(paused({ reclaimed: { files: 2, bytes: GIB } }), on), 'not_enough')
  assert.match(reclaimCauseLine(paused({ reclaimed: { files: 0 } }), on), /found nothing of its own/)
})

test('the low mark field sends only a change, and empty removes the override', () => {
  assert.deepEqual(lowMarkPatch('4096', 0), { low_free_mib: 4096 })
  assert.deepEqual(lowMarkPatch('', 4096), { low_free_mib: null })
  assert.equal(lowMarkPatch('', 0), undefined)
  assert.equal(lowMarkPatch('4096', 4096), undefined)
  for (const bad of ['0', '-1', '1.5', '4GB']) assert.equal(lowMarkPatch(bad, 0), null)
})

test('the source of the mark, and a mark the worker has not applied yet', () => {
  assert.equal(lowMarkSource({ low_free_override_mib: 1 }), 'node')
  assert.equal(lowMarkSource({ cluster_low_free_mib: 1 }), 'cluster')
  assert.equal(lowMarkSource({}), 'automatic')
  const cache = { reported: true, enabled: true, low_free_override_mib: 1024, status: { low_watermark_bytes: 2 * GIB } }
  assert.equal(lowMarkWaiting(cache), true)
  assert.equal(lowMarkWaiting({ ...cache, status: { low_watermark_bytes: GIB } }), false)
})

test('a hash target opens every disclosure around it and scrolls into view', () => {
  const outer = { tagName: 'DETAILS', open: false, parentElement: null }
  const inner = { tagName: 'DETAILS', open: false, parentElement: outer }
  let scrolled = false
  const field = { tagName: 'DIV', parentElement: inner, scrollIntoView: () => { scrolled = true } }
  openAncestors(field)
  assert.deepEqual([inner.open, outer.open], [true, true])
  inner.open = false
  assert.equal(revealById('x', { getElementById: () => field }), true)
  assert.equal(inner.open && scrolled, true)
  assert.equal(revealById('x', { getElementById: () => null }), false)
})
