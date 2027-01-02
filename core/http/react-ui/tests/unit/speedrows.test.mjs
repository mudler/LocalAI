import test from 'node:test'
import assert from 'node:assert/strict'
import { normalizeSchema, readProfile, withProfile, resolveProfile, speedSet, CUSTOM_PROFILE, describeChanges } from '../../src/utils/engineSettings.js'
import { readEngineDefaults } from '../../src/utils/engineDefaults.js'
import {
  advancedGroups, allOff, plainUpstreamPreset, rowApplies, rowLevel, rowLine, setSwitches,
} from '../../src/utils/speedRows.js'
import SCHEMA from '../../e2e/fixtures/engine-llamacpp-schema.json' with { type: 'json' }

const schema = normalizeSchema(SCHEMA)
// The number of single switches in the fixture: every option of the group except the Maximum option of each row.
const SWITCHES = SCHEMA.flags.filter(f => f.group === 'localai_patches' && !SCHEMA.speed_rows.some(r => r.max_key === f.key)).length
const row = (id) => schema.speedRows.find(r => r.id === id)
const prompts = row('prompts')
const replies = row('replies')
const disk = row('larger_than_memory')
const profile = (r, level) => r.profiles.find(p => p.level === level)
const optionsOf = (r) => r.switches.map(s => s.option)
const off = (r) => r.switches.map(s => `${s.option}:false`)
// The older form of Maximum: every Maximum switch of the row true.
const legacyMax = (r) => r.switches.filter(s => s.maximum).map(s => `${s.option}:true`)

test('speed rows: the schema gives the rows in order, each with its levels and a profile per level', () => {
  assert.deepEqual(schema.speedRows.map(r => r.id), ['prompts', 'replies', 'larger_than_memory'])
  assert.deepEqual(prompts.levels, ['off', 'auto', 'max'])
  assert.deepEqual(replies.levels, ['off', 'auto', 'max'])
  assert.deepEqual(disk.levels, ['off', 'auto'])
  assert.equal(disk.needs, 'disk')
  assert.equal(prompts.needs, '')
  for (const r of schema.speedRows) {
    assert.equal(r.set, speedSet(r.id))
    assert.deepEqual(r.profiles.map(p => p.level), r.levels)
    assert.ok(r.profiles.every(p => p.profile && p.set === r.set))
  }
  // Every switch of every row is an item of the schema, once.
  const ids = schema.speedRows.flatMap(r => r.switches.map(s => s.id))
  assert.equal(new Set(ids).size, ids.length)
  assert.ok(ids.every(id => schema.items.some(i => i.id === id)))
})

test('speed rows: Off writes every switch of the row false, Automatic writes none, Maximum only the option of the row', () => {
  assert.equal(prompts.maxItem, 'options.localai_maximum_prompts')
  assert.equal(replies.maxItem, 'options.localai_maximum_replies')
  assert.equal(disk.maxItem, '')
  for (const r of schema.speedRows) {
    const offs = profile(r, 'off').settings
    assert.ok(r.switches.every(s => offs[s.id] === false), r.id)
    assert.ok(Object.values(profile(r, 'auto').settings).every(v => v === null), r.id)
    assert.deepEqual(Object.keys(profile(r, 'auto').settings).sort(), [...r.switches.map(s => s.id), ...(r.maxItem ? [r.maxItem] : [])].sort(), r.id)
    if (!r.maxItem) continue
    // Off and Automatic unset the option of Maximum.
    assert.equal(offs[r.maxItem], null, r.id)
    // Maximum: the option true, every switch unset. The backend picks the steps for the device.
    const max = profile(r, 'max').settings
    assert.equal(max[r.maxItem], true, r.id)
    assert.ok(r.switches.every(s => max[s.id] === null), r.id)
    // The older form reads as Maximum: the Maximum switches true, the others and the option unset.
    const legacy = profile(r, 'max').legacy
    assert.equal(legacy[r.maxItem], null, r.id)
    assert.ok(r.switches.every(s => legacy[s.id] === (s.maximum ? true : null)), r.id)
  }
  const taking = prompts.switches.filter(s => s.maximum).map(s => s.id).sort()
  assert.deepEqual(taking, ['options.localai_ext_moe_fp4', 'options.localai_ext_rows16', 'options.localai_gdn_heads', 'options.localai_gdn_ninfer', 'options.localai_gdn_qkv_bf16', 'options.localai_gdn_z_bf16', 'options.localai_int8_dense', 'options.localai_int8_dense_early', 'options.localai_int8_dense_wide', 'options.localai_prompt_chunk'])
  // Only a switch that changes the output takes part in Maximum.
  assert.ok(schema.speedRows.flatMap(r => r.switches).filter(s => s.maximum).every(s => s.changesOutput && s.quality))
  assert.deepEqual(replies.switches.filter(s => s.maximum).map(s => s.option).sort(), ['localai_ext_head_sketch', 'localai_li_small_tile', 'localai_mmvq_geom', 'localai_moe_groups'])
})

test('speed rows: a level is read back from the options, and a mix reads Custom', () => {
  const level = (values, r = prompts) => rowLevel(schema, values, r)
  // No switch set: Automatic. Other options do not matter.
  assert.equal(level({}), 'auto')
  assert.equal(level({ context_size: 8192, options: ['ubatch:64', 'keep:1'] }), 'auto')
  // Every switch of the row off: Off, in any spelling that reads false.
  assert.equal(level({ options: ['keep:1', ...off(prompts)] }), 'off')
  assert.equal(level({ options: optionsOf(prompts).map(o => `${o}:off`) }), 'off')
  // The option of Maximum on and every switch unset: Maximum.
  assert.equal(level({ options: ['localai_maximum_prompts:true'] }), 'max')
  assert.equal(level({ options: ['localai_maximum_replies:true'] }, replies), 'max')
  assert.equal(level({ options: ['localai_maximum_replies:true'] }), 'auto')
  // A switch set beside it, or the option false: Custom.
  assert.equal(level({ options: ['localai_maximum_prompts:true', 'localai_int8_dense:false'] }), CUSTOM_PROFILE)
  assert.equal(level({ options: ['localai_maximum_prompts:false'] }), CUSTOM_PROFILE)
  // The older form, the Maximum switches on and the rest unset, still reads as Maximum.
  assert.equal(level({ options: ['localai_int8_dense:true', 'localai_gdn_ninfer:true', 'localai_gdn_heads:true', 'localai_int8_dense_wide:true', 'localai_ext_rows16:true', 'localai_prompt_chunk:true', 'localai_ext_moe_fp4:true', 'localai_gdn_qkv_bf16:true', 'localai_gdn_z_bf16:true', 'localai_int8_dense_early:true'] }), 'max')
  assert.equal(level({ options: legacyMax(replies) }, replies), 'max')
  // Not with the option of Maximum set as well, nor with another switch of the row set.
  assert.equal(level({ options: [...legacyMax(prompts), 'localai_maximum_prompts:true'] }), CUSTOM_PROFILE)
  assert.equal(level({ options: [...legacyMax(prompts), 'localai_glue:false'] }), CUSTOM_PROFILE)
  // Some switches, or other values: Custom.
  assert.equal(level({ options: ['localai_int8_dense:true'] }), CUSTOM_PROFILE)
  assert.equal(level({ options: ['localai_glue:false'] }), CUSTOM_PROFILE)
  assert.equal(level({ options: off(prompts).slice(1) }), CUSTOM_PROFILE)
  assert.equal(level({ options: optionsOf(prompts).map(o => `${o}:true`) }), CUSTOM_PROFILE)
  // One row never reads the switches of another.
  assert.equal(level({ options: off(replies) }), 'auto')
  assert.equal(level({ options: off(replies) }, replies), 'off')
  assert.equal(level({ options: off(prompts) }, replies), 'auto')
  // A row without a Maximum level reads a file that sets true as Custom.
  assert.equal(level({ options: ['localai_moe_stream:true'] }, disk), CUSTOM_PROFILE)
  // The switches of no row (one kind of hardware) change no level.
  assert.equal(level({ options: ['localai_metal_fa_gqa:false', 'localai_drop_page_cache:false'] }), 'auto')
})

test('speed rows: picking a level writes or removes only the switches of its row', () => {
  const pick = (values, r, level) => withProfile(schema, values, resolveProfile(profile(r, level), undefined))
  const base = { context_size: 8192, options: ['keep:1', 'localai_metal_fa_gqa:false'] }

  const offed = pick(base, prompts, 'off')
  assert.equal(offed.context_size, 8192)
  assert.deepEqual([...offed.options].sort(), ['keep:1', 'localai_metal_fa_gqa:false', ...off(prompts)].sort())
  assert.equal(rowLevel(schema, offed, prompts), 'off')

  // Back to Automatic removes the entries of the row and nothing else.
  const back = pick(offed, prompts, 'auto')
  assert.deepEqual(back.options, ['keep:1', 'localai_metal_fa_gqa:false'])

  // Maximum writes the option of the row and no switch; leaving it removes the option.
  const max = pick(back, prompts, 'max')
  assert.deepEqual([...max.options].sort(), ['keep:1', 'localai_maximum_prompts:true', 'localai_metal_fa_gqa:false'])
  assert.equal(rowLevel(schema, max, prompts), 'max')
  assert.equal(rowLevel(schema, max, replies), 'auto')
  const maxOff = pick(max, prompts, 'off')
  assert.deepEqual(maxOff.options.filter(e => e.startsWith('localai_int8')), ['localai_int8_dense:false', 'localai_int8_dense_wide:false', 'localai_int8_dense_band:false', 'localai_int8_dense_tma:false', 'localai_int8_dense_early:false'])
  assert.ok(!maxOff.options.some(e => e.startsWith('localai_maximum')))
  assert.deepEqual(pick(max, prompts, 'auto').options, ['keep:1', 'localai_metal_fa_gqa:false'])
  // From Off, Maximum removes the false switches.
  assert.deepEqual([...pick(offed, prompts, 'max').options].sort(), ['keep:1', 'localai_maximum_prompts:true', 'localai_metal_fa_gqa:false'])

  // A level of one row keeps the other row as it is.
  const both = pick(offed, replies, 'off')
  assert.equal(rowLevel(schema, both, prompts), 'off')
  assert.equal(rowLevel(schema, both, replies), 'off')
  assert.equal(rowLevel(schema, pick(both, replies, 'auto'), prompts), 'off')

  // From Custom either level gives a clean row: a hand-set switch is replaced.
  const custom = { options: ['localai_glue:true', 'localai_mmq_group:false', 'keep:1'] }
  assert.equal(rowLevel(schema, custom, prompts), CUSTOM_PROFILE)
  assert.deepEqual(pick(custom, prompts, 'off').options.filter(e => e.startsWith('localai_glue')), ['localai_glue:false'])
  // Automatic from Custom removes every switch of the row and keeps the rest.
  assert.deepEqual(pick(custom, prompts, 'auto').options, ['keep:1'])

  // A switch edited after a level reads as Custom, and the undo list is the plain list of changes.
  const edited = { ...offed, options: offed.options.filter(e => e !== 'localai_glue:false') }
  assert.equal(rowLevel(schema, edited, prompts), CUSTOM_PROFILE)
  assert.equal(describeChanges(schema, base, offed).length, prompts.switches.length)
})

test('speed rows: a file in the older form of Maximum keeps its values until another level is picked', () => {
  const pick = (values, r, level) => withProfile(schema, values, resolveProfile(profile(r, level), undefined))
  const old = { options: ['keep:1', ...legacyMax(prompts), ...legacyMax(replies)] }
  assert.equal(rowLevel(schema, old, prompts), 'max')
  assert.equal(rowLevel(schema, old, replies), 'max')
  // Nothing is rewritten while the level stays: the file has no change to list.
  assert.equal(describeChanges(schema, old, old).length, 0)
  // Off and Automatic write the new form of the row, and leave the other row in the older form.
  const offed = pick(old, prompts, 'off')
  assert.deepEqual([...offed.options].sort(), ['keep:1', ...off(prompts), ...legacyMax(replies)].sort())
  assert.equal(rowLevel(schema, offed, replies), 'max')
  assert.deepEqual(pick(old, prompts, 'auto').options, ['keep:1', ...legacyMax(replies)])
  // Picking Maximum again from Automatic writes the option, not the switches.
  assert.deepEqual(pick(pick(old, prompts, 'auto'), prompts, 'max').options.filter(e => !legacyMax(replies).includes(e)), ['keep:1', 'localai_maximum_prompts:true'])
})

test('speed rows: a saved file keeps its meaning, as the old patch profiles wrote it', () => {
  const all = schema.items.filter(i => i.group === 'localai_patches' && !i.maxOfRow)
  assert.equal(all.length, SWITCHES)
  // The two options of Maximum are in the group too, each marked with its row.
  assert.deepEqual(schema.items.filter(i => i.maxOfRow).map(i => [i.option, i.maxOfRow]), [['localai_maximum_prompts', 'prompts'], ['localai_maximum_replies', 'replies']])
  // Upstream llama.cpp wrote every switch false: every row reads Off, and the hardware-only ones are in the Advanced fold.
  const upstream = { options: all.map(i => `${i.option}:false`) }
  for (const r of schema.speedRows) assert.equal(rowLevel(schema, upstream, r), 'off', r.id)
  assert.equal(allOff(schema, upstream), true)
  // Recommended wrote nothing: every row is Automatic.
  for (const r of schema.speedRows) assert.equal(rowLevel(schema, {}, r), 'auto', r.id)
  assert.equal(allOff(schema, {}), false)
  // The other sets do not read the switches.
  assert.equal(readProfile(schema, upstream), 'balanced')
})

test('speed rows: the plain upstream link sets every row to Off and nothing else', () => {
  const plain = plainUpstreamPreset(schema)
  assert.equal(plain.profile, false)
  const speed = schema.speedRows.flatMap(r => r.switches)
  assert.deepEqual(Object.keys(plain.settings).sort(), speed.map(s => s.id).sort())
  assert.ok(Object.values(plain.settings).every(v => v === false))
  // The steps of one kind of hardware are not written.
  assert.ok(!('options.localai_metal_fa_gqa' in plain.settings))
})

const sw = (option, state, set_by = 'default') => ({ option, state, set_by })
const GB10 = readEngineDefaults({
  id: 'm',
  engine_defaults: {
    devices: [{ name: 'NVIDIA GB10', backend: 'CUDA', memory: 'shared', generation: 'sm_121' }],
    switches: [
      ...optionsOf(prompts).map((o, i) => sw(o, i < 3 ? 'on' : 'off')),
      ...optionsOf(replies).map(o => sw(o, 'not_used')),
      sw('localai_moe_stream', 'not_used'), sw('localai_moe_prefetch', 'not_used'), sw('localai_moe_cache_preload', 'not_used'), sw('localai_prompt_sweep', 'not_used'),
    ],
  },
})

test('speed rows: the line under a level says what it does on the loaded hardware', () => {
  // Before a model is loaded the line counts the steps of the schema.
  assert.deepEqual(rowLine(schema, {}, prompts, 'auto', null), { key: 'autoUnknown', params: { count: prompts.switches.length } })
  assert.deepEqual(rowLine(schema, {}, prompts, 'off', null), { key: 'off', params: {} })
  assert.deepEqual(rowLine(schema, {}, prompts, 'max', null), { key: 'max', params: { count: 10 } })
  // A report that does not know the row keeps the line of the schema.
  assert.deepEqual(rowLine(schema, {}, prompts, 'max', readEngineDefaults({ id: 'm', engine_defaults: { devices: [], switches: [sw('localai_moe_stream', 'on')] } })), { key: 'max', params: { count: 10 } })
  // With a report the line counts the steps that are on, and says when some change the output.
  const line = rowLine(schema, {}, prompts, 'auto', GB10)
  assert.equal(line.params.count, 3)
  const onOnes = prompts.switches.slice(0, 3)
  assert.equal(line.key, onOnes.some(s => s.changesOutput) ? 'autoChanges' : 'auto')
  assert.equal(line.params.changes, onOnes.filter(s => s.changesOutput).length)
  // Nothing on for this hardware.
  assert.deepEqual(rowLine(schema, {}, replies, 'auto', GB10), { key: 'autoNone', params: {} })
  // Custom counts the switches set by hand.
  const values = { options: ['localai_glue:true', 'localai_hc_norm:false'] }
  assert.deepEqual(rowLine(schema, values, prompts, CUSTOM_PROFILE, null), { key: 'custom', params: { count: 2 } })
  assert.equal(setSwitches(schema, values, prompts), 2)
  assert.equal(setSwitches(schema, values, replies), 0)
})

test('speed rows: on Maximum the line counts the Maximum steps that apply on this device', () => {
  const maxOf = (r) => r.switches.filter(s => s.maximum).map(s => s.option)
  const report = (rows) => readEngineDefaults({
    id: 'm',
    engine_defaults: {
      devices: [{ name: 'NVIDIA GB10', backend: 'CUDA', memory: 'shared', generation: 'sm_121' }],
      switches: [...prompts.switches, ...replies.switches].map(s => rows(s)),
    },
  })
  const values = { options: ['localai_maximum_prompts:true', 'localai_maximum_replies:true'] }
  // Thor or GB10: the backend turned every Maximum step on and says so.
  const measured = report(s => (s.maximum ? sw(s.option, 'on', 'maximum') : sw(s.option, 'off')))
  assert.deepEqual(rowLine(schema, values, prompts, 'max', measured), { key: 'maxApplies', params: { count: 10, total: 10 } })
  assert.deepEqual(rowLine(schema, values, replies, 'max', measured), { key: 'maxApplies', params: { count: 4, total: 4 } })
  // A device of no measured class: Maximum turns nothing on. A step that Automatic turns on does not count.
  const other = report(s => sw(s.option, s.option === 'localai_int8_dense' ? 'on' : 'off'))
  assert.deepEqual(rowLine(schema, values, prompts, 'max', other), { key: 'maxApplies', params: { count: 0, total: 10 } })
  // A step that the hardware does not use does not count either.
  const some = report(s => (s.option === 'localai_ext_moe_fp4' ? sw(s.option, 'not_used') : s.maximum ? sw(s.option, 'on', 'maximum') : sw(s.option, 'off')))
  assert.deepEqual(rowLine(schema, values, prompts, 'max', some), { key: 'maxApplies', params: { count: 9, total: 10 } })
  // The older form forces each step on through the model: those count too.
  const forced = report(s => (maxOf(prompts).includes(s.option) && s.option !== 'localai_prompt_chunk' ? sw(s.option, 'on', 'model') : sw(s.option, 'off')))
  assert.deepEqual(rowLine(schema, { options: legacyMax(prompts) }, prompts, 'max', forced), { key: 'maxApplies', params: { count: 9, total: 10 } })
})

test('speed rows: a row is drawn only where it applies to the model', () => {
  // Before a model is loaded: the two speed rows, and the disk row only when a switch of it is set.
  assert.equal(rowApplies(schema, {}, prompts, null), true)
  assert.equal(rowApplies(schema, {}, replies, null), true)
  assert.equal(rowApplies(schema, {}, disk, null), false)
  assert.equal(rowApplies(schema, { options: ['localai_moe_stream:false'] }, disk, null), true)
  // A report that rules a whole row out hides it, unless the file sets one of its switches.
  assert.equal(rowApplies(schema, {}, prompts, GB10), true)
  assert.equal(rowApplies(schema, {}, replies, GB10), false)
  assert.equal(rowApplies(schema, { options: ['localai_pdl_stage:false'] }, replies, GB10), true)
  // So does the option of Maximum of the row.
  assert.equal(rowApplies(schema, { options: ['localai_maximum_replies:true'] }, replies, GB10), true)
  // The streaming steps are on for any GPU, so the disk row follows the memory fit of the loaded model.
  const streaming = readEngineDefaults({ id: 'm', engine_defaults: { devices: [], switches: [sw('localai_moe_stream', 'on'), sw('localai_moe_prefetch', 'off')] } })
  assert.equal(rowApplies(schema, {}, disk, streaming), false)
  assert.equal(rowApplies(schema, {}, disk, streaming, { streaming: false, cacheMiB: null }), false)
  assert.equal(rowApplies(schema, {}, disk, streaming, { streaming: true, cacheMiB: null }), true)
  assert.equal(rowApplies(schema, {}, disk, streaming, { streaming: false, cacheMiB: 2048 }), true)
  // A report that rules the steps out keeps the row hidden whatever the fit says.
  assert.equal(rowApplies(schema, {}, disk, GB10, { streaming: true, cacheMiB: 2048 }), false)
})

test('speed rows: the Advanced fold lists every switch once, grouped by row, the hardware-only ones last', () => {
  const groups = advancedGroups(schema)
  assert.deepEqual(groups.map(g => g.row), ['prompts', 'replies', 'larger_than_memory', null])
  assert.equal(groups.reduce((n, g) => n + g.items.length, 0), SWITCHES)
  // The options of Maximum are no single switches: only the level of their row writes them.
  assert.ok(!groups.flatMap(g => g.items).some(i => i.maxOfRow))
  assert.deepEqual(groups[3].items.map(i => i.option).sort(), [
    'localai_drop_page_cache', 'localai_exact_verify', 'localai_metal_fa_gqa', 'localai_metal_moe_fewrow', 'localai_moe_reduce_order', 'localai_mxfp4_gb10', 'localai_prompt_lane', 'localai_rdna35_fa_wmma_nogqa', 'localai_rdna35_q6k_mmq',
  ])
  // Each item says whether it changes the output, and then how.
  for (const g of groups) for (const i of g.items) assert.equal(i.changesOutput, i.quality !== '', i.id)
  assert.equal(schema.items.find(i => i.option === 'localai_pdl_stage').changesOutput, false)
  assert.equal(schema.items.find(i => i.option === 'localai_int8_dense').changesOutput, true)
})

test('speed rows: an engine with no speed rows has none', () => {
  const none = normalizeSchema({ id: 'toy', name: 'Toy', flags: [], capabilities: [], groups: [] })
  assert.deepEqual(none.speedRows, [])
  assert.deepEqual(advancedGroups(none), [])
  assert.equal(allOff(none, {}), false)
})

// The Custom choice of the streams row.
import { MAX_SLOTS, readSlots, slotsProfile, validateSlots } from '../../src/utils/engineSettings.js'

const CONC = 'concurrency'
const slotsHeld = (values, kind = 'discrete') => readProfile(schema, values, { set: CONC, kind })
const writeSlots = (values, n, kind = 'discrete') => withProfile(schema, values, resolveProfile(slotsProfile(schema, n), kind))

test('custom slots: the built-in choices include 2 and 4 with the pattern of 8', () => {
  assert.deepEqual(schema.concurrency.map(p => p.streams), [0, 2, 4, 8, 16, 32])
  const two = schema.concurrency.find(p => p.id === 'streams2')
  assert.deepEqual(two.settings, { 'options.parallel': 2, 'options.paged_kv': true, 'options.paged_preempt': true })
  assert.equal(slotsHeld(withProfile(schema, {}, resolveProfile(two, 'discrete'))), 'streams2')
  const four = schema.concurrency.find(p => p.id === 'streams4')
  assert.equal(slotsHeld(withProfile(schema, {}, resolveProfile(four, 'unified')), 'unified'), 'streams4')
})

test('custom slots: a typed number is validated and never clamped', () => {
  assert.deepEqual(validateSlots('3'), { ok: true, value: 3 })
  assert.deepEqual(validateSlots(' 12 '), { ok: true, value: 12 })
  assert.deepEqual(validateSlots(String(MAX_SLOTS)), { ok: true, value: MAX_SLOTS })
  assert.equal(validateSlots('0').error, 'min')
  assert.equal(validateSlots(String(MAX_SLOTS + 1)).error, 'max')
  for (const bad of ['', 'abc', '2.5', '-1', '1e3', '3 4']) assert.deepEqual(validateSlots(bad), { ok: false, error: 'integer' }, bad)
})

test('custom slots: N resolves to the largest built-in choice at or below it, with N written as the slots', () => {
  const written = (n, kind) => writeSlots({}, n, kind)
  // Between choices: the values of the choice below, with the typed slots.
  const three = written(3)
  assert.deepEqual([...three.options].sort(), ['paged_kv:true', 'paged_preempt:true', 'parallel:3'])
  assert.equal(slotsHeld(three), CUSTOM_PROFILE)
  assert.equal(readSlots(schema, three), 3)
  const twelve = written(12)
  assert.deepEqual([...twelve.options].sort(), ['paged_kv:true', 'paged_preempt:true', 'parallel:12'])
  // From 16 the load-dependent values follow: GPU sampling on, no drafting.
  const twenty = written(20)
  assert.ok(twenty.options.includes('backend_sampling:on') && twenty.options.includes('spec_type:none') && twenty.options.includes('parallel:20'))
  // From 32 on a discrete card the cache is 8-bit, as for 32+.
  const fifty = written(50)
  assert.equal(fifty.cache_type_k, 'q8_0')
  assert.ok(fifty.options.includes('parallel:50'))
  // One slot: Default's unset values and parallel:1.
  assert.deepEqual(written(1).options, ['parallel:1'])
  // The prompt cache is a set of its own: no stream count writes it.
  for (const kind of ['unified', 'discrete']) assert.ok(!written(3, kind).options.some(o => o.startsWith('cache_ram')), kind)
})

test('custom slots: a number that matches a built-in choice reads as that choice, any other as Custom with the number', () => {
  for (const [n, id] of [[2, 'streams2'], [4, 'streams4'], [8, 'streams8'], [16, 'streams16'], [32, 'streams32']]) {
    assert.equal(slotsHeld(writeSlots({}, n)), id, String(n))
  }
  for (const n of [1, 3, 5, 12, 20, 64]) {
    const v = writeSlots({}, n)
    assert.equal(slotsHeld(v), CUSTOM_PROFILE, String(n))
    assert.equal(readSlots(schema, v), n)
  }
  // Nothing written is Default, with no number.
  assert.equal(slotsHeld({}), 'concurrencyDefault')
  assert.equal(readSlots(schema, {}), undefined)
  // A file with only the slots reads as Custom with the number.
  assert.equal(slotsHeld({ options: ['parallel:6'] }), CUSTOM_PROFILE)
  assert.equal(readSlots(schema, { options: ['parallel:6'] }), 6)
  // A value that is no slot count is no number.
  assert.equal(readSlots(schema, { options: ['parallel:-1'] }), undefined)
})

test('custom slots: moving between Custom, a built-in choice and Default removes what the first wrote', () => {
  const custom = writeSlots({ options: ['keep:1'] }, 20)
  const def = withProfile(schema, custom, resolveProfile(schema.concurrency[0], 'discrete'))
  assert.deepEqual(def.options, ['keep:1'])
  const eight = writeSlots(custom, 8)
  assert.equal(slotsHeld(eight), 'streams8')
  assert.ok(!eight.options.includes('backend_sampling:on'))
  assert.deepEqual(writeSlots(writeSlots({}, 3), 5).options.filter(o => o.startsWith('parallel')), ['parallel:5'])
})

test('speed rows: each row counts only its own switches, also when two rows have the same count', () => {
  const report = (promptsOn, repliesOn) => readEngineDefaults({
    id: 'm',
    engine_defaults: {
      devices: [{ name: 'NVIDIA GB10', backend: 'CUDA', memory: 'shared', generation: 'sm_121' }],
      switches: [
        ...optionsOf(prompts).map((o, i) => sw(o, i < promptsOn ? 'on' : 'off')),
        ...optionsOf(replies).map((o, i) => sw(o, i < repliesOn ? 'on' : 'off')),
        sw('localai_moe_stream', 'not_used'), sw('localai_moe_prefetch', 'not_used'), sw('localai_moe_cache_preload', 'not_used'), sw('localai_prompt_sweep', 'not_used'),
      ],
    },
  })
  const count = (r, row) => rowLine(schema, {}, row, 'auto', r).params.count
  // The same count in two rows is a coincidence of the report, not a shared count.
  assert.equal(count(report(5, 5), prompts), 5)
  assert.equal(count(report(5, 5), replies), 5)
  // Changing one row's switches moves only that row's count.
  assert.equal(count(report(4, 5), prompts), 4)
  assert.equal(count(report(4, 5), replies), 5)
  assert.equal(count(report(5, 9), prompts), 5)
  assert.equal(count(report(5, 9), replies), 9)
})
