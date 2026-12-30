// SPDX-License-Identifier: MIT
// The cluster copy of the disk prompt cache on the Settings page.
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { FIELDS, FIELD_BY_KEY, setValue, normalizeLoaded } from '../../src/utils/settingsSchema.js'
import { pendingChanges, payloadFor } from '../../src/utils/settingsPending.js'
import { clusterCopyRefusal, clusterCopyState, clusterSkips } from '../../src/utils/promptCache.js'
import { localizeField } from '../../src/components/settings/localizeField.js'

const KEYS = ['prompt_cache_cluster', 'prompt_cache_cluster_max_size_mib', 'prompt_cache_cluster_user_quota_mib', 'prompt_cache_cluster_upload_mbps']
const LOCALES = ['bn', 'de', 'en', 'es', 'fr', 'id', 'it', 'ko', 'pt-BR', 'tr', 'zh-CN']
const admin = (locale) => JSON.parse(readFileSync(new URL(`../../public/locales/${locale}/admin.json`, import.meta.url), 'utf8'))
const lookup = (tree, key) => key.split('.').reduce((node, part) => node?.[part], tree)

test('the four settings are in the Prompt cache section, for distributed mode only', () => {
  for (const key of KEYS) {
    const field = FIELD_BY_KEY[key]
    assert.ok(field, key)
    assert.equal(field.group, 'memory', key)
    assert.equal(field.block, 'promptCache', key)
    assert.equal(field.distributed, true, key)
  }
  assert.deepEqual(FIELDS.filter(f => f.distributed).map(f => f.key), KEYS)
  const page = readFileSync(new URL('../../src/pages/Settings.jsx', import.meta.url), 'utf8')
  assert.match(page, /!\(f\.distributed && !clusterOn\)/)
})

test('the size, quota and speed limits need the switch', () => {
  assert.equal(FIELD_BY_KEY.prompt_cache_cluster.needs, undefined)
  for (const key of KEYS.slice(1)) assert.equal(FIELD_BY_KEY[key].needs, 'prompt_cache_cluster', key)
})

test('the switch does not claim to apply at once', () => {
  // Its description says that a model takes it fully after its next load.
  assert.equal(FIELD_BY_KEY.prompt_cache_cluster.apply, undefined)
  assert.match(admin('en').promptCacheCluster.fields.enabled.desc, /after its next load/)
})

test('a save of a cluster copy setting names the memory revision', () => {
  const initial = normalizeLoaded({ prompt_cache_cluster: false, memory_scope: 'cluster', memory_revision: 3 })
  const draft = setValue(FIELD_BY_KEY.prompt_cache_cluster, initial, true)
  assert.deepEqual(payloadFor(pendingChanges(initial, draft), draft), { prompt_cache_cluster: true, memory_revision: 3 })
})

test('the state says why there is no cluster copy', () => {
  const reason = (status) => clusterCopyState(status)?.key.split('.').pop()
  assert.equal(reason({ cluster: { enabled: false, off_reason: 'disk_cache_off' } }), 'disk_cache_off')
  assert.equal(reason({ cluster: { enabled: false, off_reason: 'no_common_store' } }), 'no_common_store')
  assert.equal(reason({ status: { state: 'paused_low_disk' }, cluster: { supported: true } }), 'paused_low_disk')
  assert.equal(reason({ status: { state: 'disabled_disk_full' }, cluster: { supported: true } }), 'disabled_disk_full')
  assert.equal(reason({ status: { state: 'on' }, cluster: { supported: false } }), 'unsupported')
  assert.equal(clusterCopyState({ status: { state: 'on' }, cluster: { supported: true } }), null)
  // A frontend that is not distributed reports no cluster part.
  assert.equal(clusterCopyState({ status: { state: 'paused_low_disk' } }), null)
  assert.equal(clusterCopyState(null), null)
})

test('a 409 with a reason is a refused switch', () => {
  const refused = (status, message, body) => clusterCopyRefusal(Object.assign(new Error(message), { status, body }))
  assert.equal(refused(409, 'no_common_store'), 'no_common_store')
  assert.equal(refused(409, 'HTTP 409', { success: false, error: 'cluster copy: disk_cache_off' }), 'disk_cache_off')
  assert.equal(refused(409, 'The settings were changed by someone else.'), null)
  assert.equal(refused(400, 'no_common_store'), null)
})

test('only the skip counts that are above zero are listed', () => {
  assert.deepEqual(clusterSkips({ skipped: { purged: 1, too_large: 2, opt_out: 0 } }), [['too_large', 2], ['purged', 1]])
  assert.deepEqual(clusterSkips(undefined), [])
})

test('every string of the cluster copy is translated in every locale', () => {
  const leaves = (node, prefix = '') => Object.entries(node).flatMap(([k, v]) => (typeof v === 'object' ? leaves(v, `${prefix}${k}.`) : [[`${prefix}${k}`, v]]))
  const english = leaves(admin('en').promptCacheCluster)
  for (const locale of LOCALES) {
    const tree = admin(locale)
    for (const [key, text] of english) {
      const own = lookup(tree.promptCacheCluster, key)
      assert.ok(own, `${locale} ${key}`)
      if (locale !== 'en' && !key.startsWith('store.')) assert.notEqual(own, text, `${locale} ${key}`)
    }
    for (const key of KEYS) {
      const shown = localizeField(FIELD_BY_KEY[key], k => lookup(tree, k))
      assert.ok(shown.label && shown.desc, `${locale} ${key}`)
    }
  }
})
