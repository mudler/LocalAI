import assert from 'node:assert/strict'
import test from 'node:test'

import {
  RECLAIM_SETTING_KEY,
  RECLAIM_SETTINGS_LINK,
  RECLAIM_TIERS,
  diskActionsOf,
  promptCacheBannerTitle,
  promptCacheMessage,
  promptCacheNeedsSpace,
  promptCacheNumbers,
  promptCacheReclaimedLine,
  reclaimErrorMessage,
  reclaimPlanLines,
  reclaimPlanOutcome,
  reclaimSwitchesLine,
} from '../../src/utils/promptCache.js'

const GiB = 1024 ** 3

const paused = {
  state: 'paused_low_disk',
  free_bytes: 40 * GiB,
  total_bytes: 1900 * GiB,
  low_watermark_bytes: 50 * GiB,
  critical_watermark_bytes: 10 * GiB,
}

test('a paused or off cache needs space, a running one does not', () => {
  assert.equal(promptCacheNeedsSpace(paused), true)
  assert.equal(promptCacheNeedsSpace({ state: 'disabled_disk_full' }), true)
  assert.equal(promptCacheNeedsSpace({ state: 'on' }), false)
  assert.equal(promptCacheNeedsSpace({ state: 'unknown' }), false)
  assert.equal(promptCacheNeedsSpace(undefined), false)
})

test('the banner numbers say how much is missing to the low mark', () => {
  assert.deepEqual(promptCacheNumbers(paused), {
    free: 40 * GiB, total: 1900 * GiB, low: 50 * GiB, critical: 10 * GiB, short: 10 * GiB,
  })
  assert.equal(promptCacheNumbers({ ...paused, free_bytes: 60 * GiB }).short, 0)
  assert.equal(promptCacheNumbers(undefined).short, 0)
})

test('the title tells paused from off', () => {
  assert.match(promptCacheBannerTitle(paused), /paused/)
  assert.match(promptCacheBannerTitle({ state: 'disabled_disk_full' }), /off/)
})

test('the message of a paused cache names the free space and the mark', () => {
  const m = promptCacheMessage(paused)
  assert.match(m, /40 GB free/)
  assert.match(m, /under the low mark of 50 GB/)
  assert.equal(promptCacheMessage({ state: 'on' }), null)
})

test('the last reclaim is told in one sentence', () => {
  assert.equal(promptCacheReclaimedLine(paused), null)
  assert.equal(promptCacheReclaimedLine({ reclaimed: { files: 3, bytes: 2 * GiB } }), 'The last reclaim freed 2 GB in 3 files.')
  assert.equal(promptCacheReclaimedLine({ reclaimed: { files: 1, bytes: GiB } }), 'The last reclaim freed 1 GB in 1 file.')
  assert.match(promptCacheReclaimedLine({ reclaimed: { files: 0, bytes: 0 } }), /nothing of its own/)
  assert.match(promptCacheReclaimedLine({ reclaimed: { files: 2, bytes: 5, dry_run: true } }), /dry run/)
})

test('a dry run is listed by tier, in the order the reclaimer runs the tiers', () => {
  const report = {
    freed: 30 * GiB,
    met: true,
    low: 50 * GiB,
    items: [
      { tier: 'prompt_cache', id: 'llama-cpp/a/x.cache', size: 5 * GiB },
      { tier: 'staging', id: 'localai-oci-1', size: 20 * GiB },
      { tier: 'prompt_cache', id: 'llama-cpp/a/y.cache', size: 5 * GiB },
    ],
  }
  const lines = reclaimPlanLines(report)
  assert.deepEqual(lines.map(l => [l.id, l.files, l.bytes]), [['staging', 1, 20 * GiB], ['prompt_cache', 2, 10 * GiB]])
  assert.deepEqual(lines[1].names, ['llama-cpp/a/x.cache', 'llama-cpp/a/y.cache'])
  assert.match(reclaimPlanOutcome(report), /brings the disk above the low mark/)
  assert.match(reclaimPlanOutcome({ ...report, met: false }), /not enough to reach the low mark of 50 GB/)
  assert.deepEqual(reclaimPlanLines({ items: [] }), [])
  assert.equal(reclaimPlanOutcome(null), null)
})

test('the errors of the reclaim call are put in the words of the page', () => {
  assert.match(reclaimErrorMessage(new Error('the reclaimer is switched off (prompt_cache_disk_reclaim)')), /Free space before pausing/)
  assert.match(reclaimErrorMessage(new Error('a reclaim run is already going on')), /Try again/)
  assert.equal(reclaimErrorMessage(new Error('boom')), 'boom')
  assert.equal(reclaimErrorMessage(null), 'Could not free space.')
})

test('there is no tier for installed models; the staged copies of a worker are the last one', () => {
  const ids = RECLAIM_TIERS.map(t => t.id)
  assert.equal(ids.includes('models'), false)
  assert.equal(ids.at(-1), 'staged_models')
  const lines = reclaimPlanLines({ items: [{ tier: 'staged_models', id: 'a', size: 5 }] })
  assert.equal(lines[0].label, 'Staged copies of models')
})

test('the switches line uses the words of the inbox items', () => {
  assert.equal(reclaimSwitchesLine({ on: true }), 'Automatic reclaim is on.')
  assert.equal(reclaimSwitchesLine({ on: false }), 'Automatic reclaim is off.')
  assert.equal(reclaimSwitchesLine({ on: true, dry_run: true }), 'Automatic reclaim only logs (dry run).')
  assert.equal(reclaimSwitchesLine(undefined), '')
})

test('an inbox item runs only the actions this feature knows', () => {
  const item = (actions, code = 'promptCache.disk.paused') => ({ code, params: { actions } })
  const good = [
    { id: 'free_space', kind: 'reclaim', label: 'Free space now' },
    { id: 'open_node', kind: 'link', label: 'Open the node page', to: '/app/nodes/n1' },
    { id: 'reclaim_on', kind: 'setting', label: 'Turn automatic reclaim on', key: RECLAIM_SETTING_KEY, value: true },
    { id: 'edit_settings', kind: 'link', label: 'Edit reclaim settings', to: RECLAIM_SETTINGS_LINK },
  ]
  assert.deepEqual(diskActionsOf(item(good)).map(a => a.id), ['free_space', 'open_node', 'reclaim_on', 'edit_settings'])
  // A page outside the app, a setting that is not the reclaim switch, a value that
  // turns something off, an unknown kind and a missing label are all dropped.
  const bad = [
    { id: 'a', kind: 'link', label: 'x', to: 'https://example.com/' },
    { id: 'b', kind: 'link', label: 'x', to: '//example.com/app/' },
    { id: 'c', kind: 'setting', label: 'x', key: 'api_keys', value: true },
    { id: 'd', kind: 'setting', label: 'x', key: RECLAIM_SETTING_KEY, value: false },
    { id: 'e', kind: 'run', label: 'x' },
    { id: 'f', kind: 'reclaim', label: '' },
  ]
  assert.deepEqual(diskActionsOf(item(bad)), [])
  // Another code never gets actions, whatever its params say.
  assert.deepEqual(diskActionsOf(item(good, 'updates.digest')), [])
  assert.deepEqual(diskActionsOf({ code: 'promptCache.disk.paused' }), [])
})
