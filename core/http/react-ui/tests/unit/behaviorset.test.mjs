// The Behavior choice of the quick setup (useBehaviorSet): which behavior the
// file holds, which ones are refused or wait, their memory figures and what a
// pick sends.
import test from 'node:test'
import assert from 'node:assert/strict'
import { closeAll, mount, React } from './domharness.mjs'
import { jsxServer } from './ssrjsx.mjs'
import { CUSTOM_PROFILE, PROMPT_CACHE_SET, normalizeSchema } from '../../src/utils/engineSettings.js'
import { withBehavior } from '../../src/utils/behaviors.js'
import SCHEMA from '../../e2e/fixtures/engine-llamacpp-schema.json' with { type: 'json' }

const h = React.createElement
const schema = normalizeSchema(SCHEMA)
const behavior = (id) => schema.behaviors.find(b => b.id === id)
const GIB = 1024 * 1024 * 1024

const server = await jsxServer()
const { useBehaviorSet } = await server.ssrLoadModule('/src/components/models/engine/useBehaviorSet.js')
test.afterEach(closeAll)
test.after(() => server.close())

const t = (k, o) => (o && 'size' in o ? `${k}:${o.size}` : k)
const noEstimates = { answers: {}, status: 'idle' }

// Renders the hook once and returns its state.
async function stateOf(props) {
  let out = null
  const Probe = () => { out = useBehaviorSet({ t, schema, estimates: noEstimates, hasEstimate: false, readOnly: false, sets: {}, onPick: () => {}, ...props }); return null }
  await mount(h(Probe))
  return out
}

const opts = { kind: 'unified', rows: ['prompts', 'replies'], modelMax: 262144 }

test('behavior set: the file decides the current choice, Custom otherwise', async () => {
  assert.equal((await stateOf({ values: {}, opts })).current, 'balanced')
  assert.equal((await stateOf({ values: withBehavior(schema, {}, behavior('manyChats'), opts), opts })).current, 'manyChats')
  assert.equal((await stateOf({ values: { options: ['cache_ram:4096'] }, opts })).current, CUSTOM_PROFILE)
  const s = await stateOf({ values: {}, opts })
  assert.deepEqual(s.rows.map(r => r.id), ['balanced', 'speedy', 'longContexts', 'manyChats', CUSTOM_PROFILE])
  assert.equal(s.rows[0].name, 'engineSettings.behaviors.balanced.name')
})

test('behavior set: a behavior waits for the trained context, and one whose choice is refused is refused', async () => {
  const waiting = await stateOf({ values: {}, opts: { ...opts, modelMax: 0 } })
  assert.equal(waiting.fits.longContexts.state, 'pending')
  assert.deepEqual(waiting.memoryOf(waiting.rows.find(r => r.id === 'longContexts')), { kind: 'off', words: 'engineSettings.behavior.needsContext' })
  assert.equal(waiting.fits.manyChats.state, 'ok')

  const small = { state: 'small', tight: false, need: 64 * GIB }
  const refused = await stateOf({ values: {}, opts, sets: { [PROMPT_CACHE_SET]: { fits: { promptCacheLarge: small, promptCacheAuto: { state: 'ok' } } } } })
  assert.equal(refused.fits.manyChats, small, 'Many chats picks Large, which does not fit')
  assert.equal(refused.fits.longContexts, small)
  assert.equal(refused.fits.speedy.state, 'ok')
  assert.deepEqual(refused.memoryOf(refused.rows.find(r => r.id === 'manyChats')), { kind: 'off', words: 'engineSettings.behavior.refused' })
})

test('behavior set: the memory figure adds the prompt cache to the estimate', async () => {
  // No estimate and no load: the cache change alone, against the 8 GiB ceiling of Automatic.
  const s = await stateOf({ values: {}, opts })
  assert.equal(s.memoryOf(s.rows.find(r => r.id === 'manyChats')).kind, 'more')
  assert.equal(s.memoryOf(s.rows.find(r => r.id === 'manyChats')).words, 'engineSettings.quick.moreShort:8 GB')
  // The load picked 4 GiB for Automatic: Large is 12 GiB more.
  const loaded = await stateOf({ values: {}, opts, autoMiB: 4096 })
  assert.equal(loaded.memoryOf(loaded.rows.find(r => r.id === 'manyChats')).words, 'engineSettings.quick.moreShort:12 GB')
  // With an estimate of the values Many chats gives: 2 GiB more KV and compute, plus the cache.
  const now = { runtime: { kv_cache_bytes: 4 * GIB, compute_bytes: 1 * GIB } }
  const estimates = { status: 'ok', answers: { __now: now, 'bh:manyChats': { runtime: { kv_cache_bytes: 6 * GIB, compute_bytes: 1 * GIB } } } }
  const both = await stateOf({ values: {}, opts, autoMiB: 4096, estimates, hasEstimate: true })
  assert.equal(both.memoryOf(both.rows.find(r => r.id === 'manyChats')).words, 'engineSettings.quick.moreShort:14 GB')
  assert.equal(both.memoryOf(both.rows.find(r => r.id === 'balanced')), null, 'the current behavior shows no change')
  assert.equal(both.memoryOf(both.rows.find(r => r.id === CUSTOM_PROFILE)), null)
})

test('behavior set: a pick sends the behavior with its options, and nothing when refused, current or read-only', async () => {
  const picks = []
  const s = await stateOf({ values: {}, opts, onPick: (p) => picks.push(p) })
  s.pick('manyChats')
  assert.equal(picks.length, 1)
  assert.equal(picks[0].behavior.id, 'manyChats')
  assert.equal(picks[0].opts, opts)
  s.pick('balanced')
  assert.equal(picks.length, 1, 'the current behavior: nothing')
  const waiting = await stateOf({ values: {}, opts: { ...opts, modelMax: 0 }, onPick: (p) => picks.push(p) })
  waiting.pick('longContexts')
  assert.equal(picks.length, 1, 'a waiting behavior: nothing')
  const ro = await stateOf({ values: {}, opts, readOnly: true, onPick: (p) => picks.push(p) })
  ro.pick('manyChats')
  assert.equal(picks.length, 1, 'read-only: nothing')
})
