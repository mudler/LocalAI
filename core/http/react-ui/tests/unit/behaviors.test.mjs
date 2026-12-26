import test from 'node:test'
import assert from 'node:assert/strict'
import {
  BATCH_SET, CONCURRENCY_SET, CUSTOM_PROFILE, PROMPT_CACHE_SET, normalizeSchema, readProfile, resolveProfile, withProfile,
} from '../../src/utils/engineSettings.js'
import { behaviorContext, behaviorSteps, contextKnown, heldBehavior, withBehavior } from '../../src/utils/behaviors.js'
import { addChanges, hostMemoryFrom, memoryKind, profileFit, promptCacheBytes, promptCacheChange } from '../../src/utils/runtimeMemory.js'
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
  // Before a load reports its size, Automatic counts as its 8 GiB ceiling, approximately.
  assert.deepEqual(promptCacheChange(schema, auto, large), { kind: 'more', bytes: 8 * GIB, text: '8 GB', approximate: true })
  assert.deepEqual(promptCacheChange(schema, auto, off), { kind: 'less', bytes: -8 * GIB, text: '8 GB', approximate: true })
  assert.equal(promptCacheChange(schema, large, off).approximate, false, 'two sizes of the file: exact')
  assert.equal(promptCacheChange(schema, auto, { options: ['cache_ram:-1'] }), null, 'no limit has no size')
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

test('behaviors: each one writes the values its choices stand for', () => {
  const sorted = (v) => [...(v.options || [])].sort()
  // Many chats: 8 streams with paged serving and the 16 GiB prompt cache, nothing else.
  const many = withBehavior(schema, {}, behavior('manyChats'), opts)
  assert.deepEqual(sorted(many), ['cache_ram:16384', 'paged_kv:true', 'paged_preempt:true', 'parallel:8'])
  assert.deepEqual(Object.keys(many).sort(), ['options'])
  // Long contexts: the 2048 batch (ubatch 2048 on unified memory), the large cache, the
  // trained context capped at 128K.
  const long = withBehavior(schema, {}, behavior('longContexts'), opts)
  assert.deepEqual(sorted(long), ['cache_ram:16384', 'ubatch:2048'])
  assert.equal(long['parameters.batch'], 2048)
  assert.equal(long.context_size, 131072)
  assert.equal(withBehavior(schema, {}, behavior('longContexts'), { ...opts, modelMax: 32768 }).context_size, 32768, 'a shorter trained context')
  assert.deepEqual(sorted(withBehavior(schema, {}, behavior('longContexts'), { ...opts, kind: 'discrete' })), ['cache_ram:16384', 'ubatch:1024'],
    'the discrete micro-batch')
  // Speedy: the option of Maximum of the two speed rows, from the raw schema; the
  // backend turns the steps on where they were measured.
  const maxOptions = SCHEMA.speed_rows.filter(r => ['prompts', 'replies'].includes(r.id)).map(r => `${r.max_key}:true`).sort()
  assert.deepEqual(maxOptions, ['localai_maximum_prompts:true', 'localai_maximum_replies:true'])
  const speedy = withBehavior(schema, {}, behavior('speedy'), opts)
  assert.deepEqual(sorted(speedy), maxOptions)
  // A file in the older form of Maximum (every Maximum switch true) still reads as Speedy.
  const oldSpeedy = { options: SCHEMA.speed_rows.filter(r => ['prompts', 'replies'].includes(r.id))
    .flatMap(r => r.switches.filter(sw => sw.maximum).map(sw => `${sw.key}:true`)) }
  assert.equal(heldBehavior(schema, oldSpeedy, opts)?.id, 'speedy')
  assert.equal(speedy.context_size, undefined, 'the normal context')
  // Balanced writes nothing on an empty file.
  assert.deepEqual(withBehavior(schema, {}, behavior('balanced'), opts), {})
  // Picking Balanced over Many chats gives the empty file back.
  assert.deepEqual(sorted(withBehavior(schema, many, behavior('balanced'), opts)), [])
})

test('behaviors: without the trained context a behavior keeps the context size and is read from its picks', () => {
  // The server could not read the model file (a model on a worker or a
  // share): the estimate gives no trained context.
  const unknown = { ...opts, modelMax: 0 }
  const picked = withBehavior(schema, {}, behavior('longContexts'), unknown)
  assert.equal(picked.context_size, undefined, 'no cap is written: the backend keeps the window of the model')
  assert.deepEqual(optionsWith(picked, 'cache_ram'), optionsWith(withBehavior(schema, {}, behavior('longContexts'), opts), 'cache_ram'), 'its picks are written')
  assert.equal(heldBehavior(schema, picked, unknown)?.id, 'longContexts', 'its picks alone make it current')
  // A context set by hand stays.
  assert.equal(withBehavior(schema, { context_size: 16384 }, behavior('longContexts'), unknown).context_size, 16384)
  assert.equal(heldBehavior(schema, { ...picked, context_size: 16384 }, unknown)?.id, 'longContexts')

  // With the trained context known, the cap is written and decides.
  const long = withBehavior(schema, {}, behavior('longContexts'), opts)
  assert.equal(long.context_size, 131072)
  assert.equal(heldBehavior(schema, long, opts)?.id, 'longContexts')
  assert.equal(heldBehavior(schema, picked, opts), null, 'its picks without the cap are not Long contexts once the cap is known')
  assert.equal(contextKnown(behavior('longContexts'), 0), false)
  assert.equal(contextKnown(behavior('longContexts'), 4096), true)
  assert.equal(contextKnown(behavior('manyChats'), 0), true, 'a behavior without a context needs no trained context')
  assert.equal(heldBehavior(schema, {}, unknown)?.id, 'balanced', 'Long contexts does not shadow Balanced')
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
  const pick32 = { id: 'x', name: 'x', picks: { [CONCURRENCY_SET]: 'streams32' }, longContext: 0 }
  const plain = withBehavior(schema, {}, pick32, { kind: 'unified' })
  assert.deepEqual([...plain.options].sort(), ['backend_sampling:on', 'paged_kv:true', 'paged_preempt:true', 'parallel:32', 'spec_type:none'])
  assert.equal(plain.cache_type_k, undefined, 'the f16 KV cache when it fits')
  const tight = withBehavior(schema, {}, pick32, { kind: 'unified', tight: (set, id) => set === CONCURRENCY_SET && id === 'streams32' })
  assert.deepEqual([tight.cache_type_k, tight.cache_type_v, tight.flash_attention], ['q8_0', 'q8_0', 'on'], 'the 8-bit cache when it does not')
  assert.deepEqual(tight.options, plain.options)
  // The tight rule of another set does not leak.
  const other = withBehavior(schema, {}, pick32, { kind: 'unified', tight: (set) => set === PROMPT_CACHE_SET })
  assert.equal(other.cache_type_k, undefined)
  assert.equal(behaviorContext({ longContext: 0 }, 1000), null)
  assert.equal(behaviorContext({ longContext: 131072 }, 0), null)
  assert.equal(BATCH_SET, 'batch')

})

test('prompt cache set: below 64 GiB of system memory Large is a warning, not a lock', () => {
  const large = cache('promptCacheLarge')
  const GB = 1e9
  // A 24 GB card on a 32 GiB host: Large stays offered, with the numbers.
  assert.deepEqual(profileFit(large, 'discrete', 24 * GB, 1, {}, 32 * GIB), { state: 'ok', tight: false, warn: { need: 64 * GIB, have: 32 * GIB } })
  // Unified memory with 32 GiB: the same warning, not "needs 64 GB".
  assert.deepEqual(profileFit(large, 'unified', 32 * GIB, 1, {}, 32 * GIB), { state: 'ok', tight: false, warn: { need: 64 * GIB, have: 32 * GIB } })
  assert.deepEqual(profileFit(large, 'system', 16 * GIB, 1, {}, 16 * GIB).state, 'ok')
  assert.deepEqual(profileFit(large, 'discrete', 24 * GB, 1, {}, 128 * GIB), { state: 'ok', tight: false }, 'a 128 GiB host: no warning')
  assert.deepEqual(profileFit(large, 'unified', 0, 1, {}, 0), { state: 'ok', tight: false }, 'unknown memory (a cluster): no warning')
  assert.equal(profileFit(cache('promptCacheAuto'), 'discrete', 24 * GB, 1, {}, 8 * GIB).warn, undefined, 'Automatic has no floor')
  // A device floor still locks: 32+ streams on a discrete card under its floor.
  const s32 = schema.concurrency.find(p => p.id === 'streams32')
  assert.equal(profileFit(s32, 'discrete', 4 * GIB, 1, {}, 128 * GIB).state, 'small')
})

test('host memory: a cluster reads nothing of the server that answers', () => {
  const single = { memory: { kind: 'unified', device: 'GPU', total: 32 * GIB }, ram: { total: 32 * GIB } }
  assert.deepEqual(hostMemoryFrom(single), { kind: 'unified', device: 'GPU', total: 32 * GIB, ram: 32 * GIB, cluster: false })
  // The frontend of a cluster: 32 GiB of its own, the workers have more.
  const cluster = { ...single, cluster: { enabled: true, node_count: 3, total_memory: 96 * GIB, is_gpu: true } }
  const m = hostMemoryFrom(cluster)
  assert.deepEqual(m, { kind: '', device: '', total: 0, ram: 0, cluster: true })
  // So the kind is the schema's fallback, no device floor, no host RAM warning.
  assert.equal(memoryKind(schema, m, '').source, 'fallback')
  assert.deepEqual(profileFit(cache('promptCacheLarge'), memoryKind(schema, m, '').kind, m.total, 1, {}, m.ram), { state: 'ok', tight: false })
  assert.equal(hostMemoryFrom({ ram: { total: 1 } }), null, 'no memory kind: nothing')
  assert.equal(hostMemoryFrom({ ...single, cluster: { enabled: false } }).cluster, false)
})
