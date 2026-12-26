import test from 'node:test'
import assert from 'node:assert/strict'
import {
  BATCH_SET, CONCURRENCY_SET, CUSTOM_PROFILE, PROMPT_CACHE_SET, normalizeSchema, readProfile, resolveProfile, withProfile,
} from '../../src/utils/engineSettings.js'
import { applyBehavior, behaviorContext, behaviorSteps, heldBehavior, withBehavior } from '../../src/utils/behaviors.js'
import { addChanges, promptCacheBytes, promptCacheChange } from '../../src/utils/runtimeMemory.js'
import { autoPromptCacheMiB, readEngineDefaults } from '../../src/utils/engineDefaults.js'
// The answer of the real handler (pkg/enginesettings), saved for the specs.
import SCHEMA from '../../e2e/fixtures/engine-llamacpp-schema.json' with { type: 'json' }

const schema = normalizeSchema(SCHEMA)
const behavior = (id) => schema.behaviors.find(b => b.id === id)
const cache = (id) => schema.promptCache.find(p => p.id === id)
const MIB = 1024 * 1024
const GIB = 1024 * MIB
const opts = { kind: 'unified', modelMax: 262144 }
const optionsWith = (values, prefix) => (values.options || []).filter(o => o.startsWith(prefix))

test('prompt cache set: Off, Automatic and Large, read back from the file', () => {
  assert.deepEqual(schema.promptCache.map(p => p.id), ['promptCacheOff', 'promptCacheAuto', 'promptCacheLarge'])
  const read = (values) => readProfile(schema, values, { set: PROMPT_CACHE_SET, kind: 'unified' })
  assert.equal(read({}), 'promptCacheAuto')
  assert.equal(read({ options: ['cache_ram:0'] }), 'promptCacheOff')
  assert.equal(read({ options: ['cache_ram:16384'] }), 'promptCacheLarge')
  // The bound the stream setups wrote before is no choice of the set.
  assert.equal(read({ options: ['cache_ram:4096'] }), CUSTOM_PROFILE)
  // Automatic removes what Large wrote.
  const large = withProfile(schema, {}, resolveProfile(cache('promptCacheLarge'), 'unified'))
  assert.deepEqual(large.options, ['cache_ram:16384'])
  assert.deepEqual(optionsWith(withProfile(schema, large, resolveProfile(cache('promptCacheAuto'), 'unified')), 'cache_ram'), [])
})

test('prompt cache set: the stream setups no longer write cache_ram', () => {
  for (const p of schema.concurrency) {
    for (const kind of ['unified', 'discrete', 'system']) {
      assert.deepEqual(optionsWith(withProfile(schema, {}, resolveProfile(p, kind)), 'cache_ram'), [], `${p.id} on ${kind}`)
    }
  }
})

test('prompt cache memory: the size of a value map and the change between two', () => {
  assert.equal(promptCacheBytes(schema, { options: ['cache_ram:16384'] }), 16 * GIB)
  assert.equal(promptCacheBytes(schema, { options: ['cache_ram:0'] }), 0)
  assert.equal(promptCacheBytes(schema, { options: ['cache_ram:-1'] }), null)
  assert.equal(promptCacheBytes(schema, {}), null, 'Automatic without a loaded model is not known')
  assert.equal(promptCacheBytes(schema, {}, 6912), 6912 * MIB)

  const auto = {}
  const large = { options: ['cache_ram:16384'] }
  const off = { options: ['cache_ram:0'] }
  assert.equal(promptCacheChange(schema, auto, large), null, 'unknown without the size Automatic picked')
  assert.deepEqual(promptCacheChange(schema, auto, large, 8192), { kind: 'more', bytes: 8 * GIB, text: '8 GB', approximate: false })
  assert.equal(promptCacheChange(schema, large, off).kind, 'less')
  assert.equal(promptCacheChange(schema, large, off).bytes, -16 * GIB)
  assert.equal(promptCacheChange(schema, auto, { ...auto }).kind, 'same', 'the same setting is no change, known or not')

  assert.equal(addChanges(null, null), null)
  assert.deepEqual(addChanges({ kind: 'more', bytes: GIB, approximate: false }, null), { kind: 'more', bytes: GIB, text: '1 GB', approximate: false })
  assert.equal(addChanges({ kind: 'more', bytes: GIB, approximate: true }, { kind: 'less', bytes: -GIB, approximate: false }).kind, 'same')
})

test('prompt cache memory: the loaded model says the size Automatic picked', () => {
  const report = readEngineDefaults({ engine_defaults: { devices: [], switches: [], prompt_cache: { ram_mib: 6912, queue_mib: 3456, set_by: 'auto' } } })
  assert.deepEqual(report.promptCache, { ramMiB: 6912, queueMiB: 3456, setBy: 'auto' })
  assert.equal(autoPromptCacheMiB(report), 6912)
  const set = readEngineDefaults({ engine_defaults: { devices: [], switches: [], prompt_cache: { ram_mib: 4096, queue_mib: 0, set_by: 'model' } } })
  assert.equal(autoPromptCacheMiB(set), null, 'a size the model file set says nothing about Automatic')
  assert.equal(readEngineDefaults({ engine_defaults: { devices: [], switches: [], prompt_cache: { ram_mib: 'x', set_by: 'auto' } } }), null)
  assert.equal(autoPromptCacheMiB(null), null)
})

test('behaviors: the schema lists them with picks of existing profiles', () => {
  assert.deepEqual(schema.behaviors.map(b => b.id), ['balanced', 'speedy', 'longContexts', 'manyChats'])
  for (const b of schema.behaviors) {
    assert.equal(behaviorSteps(schema, b, opts).length, Object.keys(b.picks).length, b.id)
  }
  assert.equal(behavior('longContexts').longContext, 131072)
})

test('behaviors: an empty file is Balanced, and each behavior reads back after it is picked', () => {
  assert.equal(heldBehavior(schema, {}, opts)?.id, 'balanced')
  for (const b of schema.behaviors) {
    const values = withBehavior(schema, {}, b, opts)
    assert.equal(heldBehavior(schema, values, opts)?.id, b.id, b.id)
  }
})

test('behaviors: picking one writes the same settings as picking each choice', () => {
  const many = withBehavior(schema, {}, behavior('manyChats'), opts)
  let byHand = {}
  byHand = withProfile(schema, byHand, resolveProfile(schema.concurrency.find(p => p.id === 'streams8'), 'unified'))
  byHand = withProfile(schema, byHand, resolveProfile(cache('promptCacheLarge'), 'unified'))
  assert.deepEqual([...many.options].sort(), [...byHand.options].sort())
  assert.equal(readProfile(schema, many, { set: CONCURRENCY_SET, kind: 'unified' }), 'streams8')

  const long = withBehavior(schema, {}, behavior('longContexts'), opts)
  assert.equal(long.context_size, 131072, 'the trained context, capped')
  assert.equal(readProfile(schema, long, { set: '', kind: 'unified' }), 'longPrompts')
  assert.equal(withBehavior(schema, {}, behavior('longContexts'), { ...opts, modelMax: 32768 }).context_size, 32768)
  assert.equal(withBehavior(schema, {}, behavior('longContexts'), { ...opts, modelMax: 0 }).context_size, undefined, 'unknown trained context: left alone')

  const speedy = withBehavior(schema, {}, behavior('speedy'), opts)
  assert.equal(readProfile(schema, speedy, { set: 'speed:prompts' }), 'max')
  assert.equal(readProfile(schema, speedy, { set: 'speed:replies' }), 'max')
})

test('behaviors: switching removes only what the previous behavior wrote', () => {
  const long = withBehavior(schema, {}, behavior('longContexts'), opts)
  const back = withBehavior(schema, long, behavior('balanced'), opts)
  assert.equal(back.context_size, undefined, 'the context Long contexts wrote goes')
  assert.deepEqual(optionsWith(back, 'cache_ram'), [])
  assert.equal(heldBehavior(schema, back, opts)?.id, 'balanced')

  // A context the person set stays.
  const mine = withBehavior(schema, { context_size: 65536 }, behavior('manyChats'), opts)
  assert.equal(withBehavior(schema, mine, behavior('balanced'), opts).context_size, 65536)

  // A set changed by hand afterwards is Custom.
  const changed = withProfile(schema, withBehavior(schema, {}, behavior('manyChats'), opts), resolveProfile(cache('promptCacheOff'), 'unified'))
  assert.equal(heldBehavior(schema, changed, opts), null)
})

test('behaviors: a speed row that does not apply is skipped when writing and reading', () => {
  const steps = behaviorSteps(schema, behavior('speedy'), { ...opts, rows: ['prompts'] })
  assert.ok(steps.every(s => s.set !== 'speed:replies'))
  const values = withBehavior(schema, {}, behavior('speedy'), { ...opts, rows: ['prompts'] })
  assert.equal(readProfile(schema, values, { set: 'speed:replies' }), 'auto')
  assert.equal(heldBehavior(schema, values, { ...opts, rows: ['prompts'] })?.id, 'speedy')
})

test('behaviors: the tight settings of a pick are used when its set says so', () => {
  const draft = {}
  applyBehavior(schema, draft, { id: 'x', name: 'x', picks: { [CONCURRENCY_SET]: 'streams32' }, longContext: 0 }, {
    kind: 'unified', tight: (set, id) => set === CONCURRENCY_SET && id === 'streams32',
  })
  assert.ok(draft.options.includes('cache_type_k:q8_0') || draft.cache_type_k === 'q8_0')
  assert.equal(behaviorContext({ longContext: 0 }, 1000), null)
  assert.equal(BATCH_SET, 'batch')
})
