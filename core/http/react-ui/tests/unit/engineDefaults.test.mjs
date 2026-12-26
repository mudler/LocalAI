import test from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULTS_FIELD, countSwitches, engineDefaultsOf, hasGpuDevice, readEngineDefaults, splitSwitches, switchReport,
} from '../../src/utils/engineDefaults.js'

const sw = (option, state, set_by = 'default', extra = {}) => ({ option, state, set_by, ...extra })
const entry = (value) => ({ id: 'm', [DEFAULTS_FIELD]: value })
const GB10 = {
  devices: [{ name: 'NVIDIA GB10', backend: 'CUDA', memory: 'shared', generation: 'sm_121' }],
  switches: [
    sw('a', 'on'),
    sw('localai_moe_group_small', 'on', 'default', { detail: 'q5_0,mxfp4' }),
    sw('c', 'not_used'),
    sw('d', 'off', 'model'),
    sw('e', 'off', 'environment'),
    sw('g', 'on', 'maximum'),
  ],
}
const items = ['a', 'localai_moe_group_small', 'c', 'd', 'e', 'f'].map(option => ({ option }))

test('engine defaults: the report is the engine_defaults field of the loaded model', () => {
  assert.equal(DEFAULTS_FIELD, 'engine_defaults')
  const report = readEngineDefaults(entry(GB10))
  assert.deepEqual(report.devices, [{ name: 'NVIDIA GB10', backend: 'CUDA', memory: 'shared', generation: 'sm_121' }])
  assert.equal(report.switches.size, 6)
  assert.equal(hasGpuDevice(report), true)
})

test('engine defaults: what each switch says', () => {
  const report = readEngineDefaults(entry(GB10))
  assert.deepEqual(switchReport(report, 'a'), { kind: 'auto', state: 'on', types: [] })
  assert.deepEqual(switchReport(report, 'localai_moe_group_small'), { kind: 'auto', state: 'on', types: ['MXFP4', 'Q5_0'] })
  assert.deepEqual(switchReport(report, 'c'), { kind: 'unused' })
  assert.deepEqual(switchReport(report, 'd'), { kind: 'model' })
  assert.deepEqual(switchReport(report, 'e'), { kind: 'environment', state: 'off' })
  // The Maximum level of its row turned it on for this device.
  assert.deepEqual(switchReport(report, 'g'), { kind: 'maximum', state: 'on' })
  assert.equal(switchReport(report, 'f'), null)
  assert.equal(switchReport(null, 'a'), null)
})

test('engine defaults: unused switches are set apart and the rest are counted', () => {
  const report = readEngineDefaults(entry(GB10))
  const { relevant, unused } = splitSwitches(report, items)
  assert.deepEqual(unused.map(i => i.option), ['c'])
  assert.deepEqual(relevant.map(i => i.option), ['a', 'localai_moe_group_small', 'd', 'e', 'f'])
  assert.deepEqual(countSwitches(report, items), { on: 2, off: 2, unused: 1 })
  assert.equal(splitSwitches(null, items).relevant.length, 6)
})

test('engine defaults: what does not make sense is unknown', () => {
  assert.equal(readEngineDefaults({ id: 'm' }), null)
  assert.equal(readEngineDefaults(entry(null)), null)
  assert.equal(readEngineDefaults(entry('on')), null)
  assert.equal(readEngineDefaults(entry({})), null)
  assert.equal(readEngineDefaults(entry({ devices: [{}], switches: [sw('a', 'maybe'), sw('', 'on'), sw('b', 'on', 'someone')] })), null)
  const report = readEngineDefaults(entry({ devices: [{ backend: 'CPU', memory: 'odd' }] }))
  assert.deepEqual(report.devices, [{ name: 'CPU', backend: 'CPU', memory: '', generation: '' }])
  assert.equal(hasGpuDevice(report), false)
})

test('engine defaults: a report is looked up by model id', () => {
  assert.ok(engineDefaultsOf([{ id: 'x' }, entry(GB10)], 'm'))
  assert.equal(engineDefaultsOf([entry(GB10)], 'n'), null)
  assert.equal(engineDefaultsOf(undefined, 'm'), null)
  assert.equal(engineDefaultsOf([entry(GB10)], ''), null)
})

test('engine defaults: detail means what its option says, and anything else is ignored', () => {
  const one = (option, state, detail) => switchReport(readEngineDefaults(entry({ switches: [sw(option, state, 'default', { detail })] })), option)
  assert.deepEqual(one('localai_moe_group_small', 'on', 'q5_0,mxfp4'), { kind: 'auto', state: 'on', types: ['MXFP4', 'Q5_0'] })
  assert.deepEqual(one('localai_moe_group_small', 'on', 'mmap'), { kind: 'auto', state: 'on', types: [] })
  assert.deepEqual(one('localai_drop_page_cache', 'not_used', 'mmap'), { kind: 'unused', reason: 'mmap' })
  assert.deepEqual(one('localai_drop_page_cache', 'not_used', 'something'), { kind: 'unused' })
  assert.deepEqual(one('localai_pdl_stage', 'not_used', 'mmap'), { kind: 'unused' })
  assert.deepEqual(one('localai_pdl_stage', 'on', 'q5_0'), { kind: 'auto', state: 'on', types: [] })
})

test('engine defaults: the draft mode of a model with a drafter', () => {
  const drafting = { mode: 'auto', set_by: 'default', types: ['draft-mtp'], n_max: 6, n_max_set_by: 'auto' }
  const report = readEngineDefaults({ engine_defaults: { devices: [], switches: [], drafting } })
  // A build without paged serving reports no stream limit.
  assert.deepEqual(report.drafting, {
    mode: 'auto', setBy: 'default', types: ['draft-mtp'], nMax: 6,
    pMin: null, pMinSetBy: '', maxStreams: null, maxStreamsSetBy: '',
  })
  const picked = readEngineDefaults({ engine_defaults: { devices: [], switches: [], drafting: {
    ...drafting, p_min: 0.75, p_min_set_by: 'auto', max_streams: 0, max_streams_set_by: 'model',
  } } }).drafting
  assert.deepEqual([picked.pMin, picked.pMinSetBy, picked.maxStreams, picked.maxStreamsSetBy], [0.75, 'auto', 0, 'model'])
  assert.equal(readEngineDefaults({ engine_defaults: { devices: [{ name: 'x' }], drafting: { mode: 'odd' } } }).drafting, null)
})
