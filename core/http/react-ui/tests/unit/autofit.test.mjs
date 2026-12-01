import test from 'node:test'
import assert from 'node:assert/strict'
import { AUTOFIT_FIELD, autofitOf, autofitWords, readAutofit } from '../../src/utils/autofit.js'

const entry = (fit) => ({ id: 'm', [AUTOFIT_FIELD]: fit })

test('autofit: a reading of the loaded model, or null', () => {
  assert.deepEqual(readAutofit(entry({ gpu_layers: 30, layers: 40, moe_cpu_layers: 10 })), { gpuLayers: 30, layers: 40, moeCpuLayers: 10 })
  assert.deepEqual(readAutofit(entry({ gpu_layers: 40, layers: 40 })), { gpuLayers: 40, layers: 40, moeCpuLayers: 0 })
  assert.equal(readAutofit({ id: 'm' }), null)
  assert.equal(readAutofit(entry({ gpu_layers: 41, layers: 40 })), null)
  assert.equal(readAutofit(entry({ gpu_layers: 'x', layers: 40 })), null)
  assert.equal(readAutofit(entry({ gpu_layers: 3, layers: 0 })), null)
  assert.equal(readAutofit(null), null)
  assert.deepEqual(autofitOf([{ id: 'other' }, entry({ gpu_layers: 1, layers: 2 })], 'm'), { gpuLayers: 1, layers: 2, moeCpuLayers: 0 })
  assert.equal(autofitOf([entry({ gpu_layers: 1, layers: 2 })], 'n'), null)
  assert.equal(autofitOf(undefined, 'm'), null)
})

test('autofit: the words say layers on the GPU and experts in system memory', () => {
  const words = (gpu, total, moe) => autofitWords({ gpuLayers: gpu, layers: total, moeCpuLayers: moe })
  assert.deepEqual(words(30, 40, 10), { key: 'placement.autofit.someMoe', values: { gpu: 30, total: 40, moe: 10 } })
  assert.equal(words(40, 40, 10).key, 'placement.autofit.allMoe')
  assert.equal(words(40, 40, 0).key, 'placement.autofit.all')
  assert.equal(words(12, 40, 0).key, 'placement.autofit.some')
  assert.equal(words(0, 40, 0).key, 'placement.autofit.cpu')
  assert.equal(autofitWords(null), null)
})
