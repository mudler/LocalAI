import test from 'node:test'
import assert from 'node:assert/strict'
import { AUTOFIT_FIELD, autofitOf, autofitWords, mibLabel, readAutofit, streamingWords } from '../../src/utils/autofit.js'

// The memory_fit object of GET /system (core/schema MemoryFit).
const fitOf = (extra = {}) => ({
  status: 'adjusted', auto_layers: true, gpu_layers: 30, total_layers: 40, expert_host_layers: 10,
  context_size: 8192, context_requested: 8192, ...extra,
})
const entry = (fit) => ({ id: 'm', [AUTOFIT_FIELD]: fit })

test('autofit: the report is the memory_fit field of the loaded model', () => {
  assert.equal(AUTOFIT_FIELD, 'memory_fit')
})

test('autofit: an adjusted report is the layers on the GPU and the experts in system memory', () => {
  const fit = readAutofit(entry(fitOf()))
  assert.equal(fit.status, 'adjusted')
  assert.equal(fit.auto, true)
  assert.equal(fit.gpuLayers, 30)
  assert.equal(fit.layers, 40)
  assert.equal(fit.moeCpuLayers, 10)
  assert.deepEqual(autofitWords(fit), {
    key: 'placement.autofit.someMoe', values: { gpu: 30, total: 40, moe: 10 },
  })
})

test('autofit: an unchanged report says every layer is on the GPU', () => {
  const fit = readAutofit(entry(fitOf({ status: 'unchanged', gpu_layers: 41, total_layers: 41, expert_host_layers: 0 })))
  assert.equal(fit.status, 'unchanged')
  assert.equal(fit.moeCpuLayers, 0)
  assert.deepEqual(autofitWords(fit), { key: 'placement.autofit.all', values: { gpu: 41, total: 41, moe: 0 } })
})

test('autofit: the words say layers on the GPU and experts in system memory', () => {
  const words = (gpu, total, moe) => autofitWords(readAutofit(entry(fitOf({ gpu_layers: gpu, total_layers: total, expert_host_layers: moe }))))
  assert.deepEqual(words(30, 40, 10), { key: 'placement.autofit.someMoe', values: { gpu: 30, total: 40, moe: 10 } })
  assert.equal(words(40, 40, 10).key, 'placement.autofit.allMoe')
  assert.equal(words(40, 40, 0).key, 'placement.autofit.all')
  assert.equal(words(12, 40, 0).key, 'placement.autofit.some')
  assert.equal(words(0, 40, 0).key, 'placement.autofit.cpu')
  assert.equal(autofitWords(null), null)
})

test('autofit: a failed or an errored fit shows its reason in a plain line', () => {
  const failed = readAutofit(entry(fitOf({ status: 'failed', reason: ' no device has enough free memory ' })))
  assert.deepEqual(autofitWords(failed), { key: 'placement.autofit.failed', values: { reason: 'no device has enough free memory' } })
  const errored = readAutofit(entry(fitOf({ status: 'error', reason: 'could not read the model' })))
  assert.deepEqual(autofitWords(errored), { key: 'placement.autofit.error', values: { reason: 'could not read the model' } })
  // No reason: a line that does not end on a colon.
  assert.equal(autofitWords(readAutofit(entry(fitOf({ status: 'failed' })))).key, 'placement.autofit.failedNoReason')
  assert.equal(autofitWords(readAutofit(entry(fitOf({ status: 'error', reason: '  ' })))).key, 'placement.autofit.errorNoReason')
  // The counts of a report that gave up may be nothing; the reason is still shown.
  assert.equal(autofitWords(readAutofit(entry(fitOf({ status: 'failed', reason: 'x', gpu_layers: 0, total_layers: 0 })))).key, 'placement.autofit.failed')
})

test('autofit: nothing is shown for an off fit, no report, or a model not placed by Auto', () => {
  assert.equal(autofitWords(readAutofit(entry(fitOf({ status: 'off', auto_layers: false })))), null)
  assert.equal(autofitWords(readAutofit(entry(fitOf({ status: 'off' })))), null)
  // The load had gpu_layers set: what it placed is not what Auto does.
  assert.equal(autofitWords(readAutofit(entry(fitOf({ auto_layers: false })))), null)
  assert.equal(autofitWords(readAutofit(entry(fitOf({ status: 'failed', reason: 'n_gpu_layers already set by user to 999, abort', auto_layers: false })))), null)
  assert.equal(readAutofit({ id: 'm' }), null)
  assert.equal(readAutofit(null), null)
  assert.equal(readAutofit(entry(null)), null)
  assert.equal(readAutofit(entry('adjusted')), null)
  assert.equal(readAutofit(entry({ gpu_layers: 30, total_layers: 40 })), null) // no status
  assert.equal(readAutofit(entry(fitOf({ status: 'unknown' }))), null)
})

test('autofit: counts that do not make sense are not shown', () => {
  const words = (extra) => autofitWords(readAutofit(entry(fitOf(extra))))
  assert.equal(words({ gpu_layers: 41, total_layers: 40 }), null)
  assert.equal(words({ gpu_layers: 'x' }), null)
  assert.equal(words({ gpu_layers: 3, total_layers: 0 }), null)
  assert.equal(words({ gpu_layers: -1 }), null)
  assert.equal(words({ gpu_layers: true }), null)
  // More experts on the host than layers is cut to the layers.
  assert.equal(readAutofit(entry(fitOf({ expert_host_layers: 99 }))).moeCpuLayers, 40)
  // A dense model or an absent field has no experts in system memory.
  assert.equal(readAutofit(entry(fitOf({ expert_host_layers: undefined }))).moeCpuLayers, 0)
})

test('autofit: a report is looked up by model id', () => {
  const list = [{ id: 'other' }, entry(fitOf({ gpu_layers: 1, total_layers: 2, expert_host_layers: 0 }))]
  assert.equal(autofitOf(list, 'm').gpuLayers, 1)
  assert.equal(autofitOf(list, 'n'), null)
  assert.equal(autofitOf(undefined, 'm'), null)
  assert.equal(autofitOf(list, ''), null)
})

test('autofit: a size in MiB reads as GiB from one GiB up', () => {
  assert.equal(mibLabel(48128), '47.0 GiB')
  assert.equal(mibLabel(22630), '22.1 GiB')
  assert.equal(mibLabel(6144), '6.0 GiB')
  assert.equal(mibLabel(1024), '1.0 GiB')
  assert.equal(mibLabel(512), '512 MiB')
})

const streamed = (extra = {}) => readAutofit(entry(fitOf({
  fit_stream: 'auto', streaming: true, host_weights_mib: 48128, ram_avail_mib: 22630, moe_cache_mib: 6144,
  stream_reasons: ['host memory needs 48128 MiB, 22630 MiB available less 2048 MiB: streaming'], ...extra,
})))

test('autofit: streaming says the model needs more than is available, with the expert cache', () => {
  const fit = streamed()
  assert.equal(fit.streaming, true)
  assert.equal(fit.fitStream, 'auto')
  assert.equal(fit.hostMiB, 48128)
  assert.equal(fit.ramMiB, 22630)
  assert.equal(fit.cacheMiB, 6144)
  assert.equal(fit.cacheAuto, false)
  assert.equal(streamed({ moe_cache_auto: true }).cacheAuto, true)
  assert.deepEqual(streamingWords(fit), {
    lead: { key: 'placement.streaming.noFit', values: { need: '47.0 GiB', avail: '22.1 GiB' } },
    cache: { key: 'placement.streaming.cache', values: { size: '6.0 GiB' } },
    slow: 'placement.streaming.slow',
  })
})

test('autofit: streaming without a cache has no cache sentence', () => {
  assert.equal(streamingWords(streamed({ moe_cache_mib: 0 })).cache, null)
  assert.equal(streamingWords(streamed({ moe_cache_mib: undefined })).cache, null)
})

test('autofit: streaming without a measure says only that experts are read from the SSD', () => {
  // The backend sends -1 for "not measured" and leaves the field out for none.
  for (const extra of [{ host_weights_mib: -1 }, { ram_avail_mib: -1 }, { host_weights_mib: undefined, ram_avail_mib: undefined }]) {
    const fit = streamed(extra)
    assert.equal(streamingWords(fit).lead.key, 'placement.streaming.plain')
    assert.deepEqual(streamingWords(fit).lead.values, {})
  }
})

test('autofit: streaming set to On on a model that fits says it is set, not that it is too big', () => {
  const fits = streamingWords(streamed({ fit_stream: 'on', host_weights_mib: 8192, ram_avail_mib: 32768 }))
  assert.equal(fits.lead.key, 'placement.streaming.on')
  // On with a model that does not fit is the same case as Auto: it is too big.
  assert.equal(streamingWords(streamed({ fit_stream: 'on' })).lead.key, 'placement.streaming.noFit')
  // On with nothing measured says it is set.
  assert.equal(streamingWords(streamed({ fit_stream: 'on', host_weights_mib: -1 })).lead.key, 'placement.streaming.on')
})

test('autofit: no streaming line unless the model is streamed, and none when the mode is off', () => {
  assert.equal(streamingWords(null), null)
  assert.equal(streamingWords(streamed({ streaming: false })), null)
  assert.equal(streamingWords(streamed({ streaming: undefined })), null)
  assert.equal(streamingWords(streamed({ fit_stream: 'off' })), null)
  // A server without fit_stream sends none of its fields.
  assert.equal(streamingWords(readAutofit(entry(fitOf()))), null)
  assert.equal(readAutofit(entry(fitOf())).fitStream, '')
  assert.equal(readAutofit(entry(fitOf({ fit_stream: 'sometimes' }))).fitStream, '')
})

test('autofit: streaming is shown whatever the placement of the load was', () => {
  // The line about the layers is Auto's; the one about the SSD is not.
  const fit = streamed({ auto_layers: false, gpu_layers: 20 })
  assert.equal(autofitWords(fit), null)
  assert.equal(streamingWords(fit).lead.key, 'placement.streaming.noFit')
})
