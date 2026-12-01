// What llama.cpp's fitting decided for a loaded model whose placement is
// Auto: how many layers went to the GPU and how many layers keep their MoE
// experts in system memory.
//
// PLACEHOLDER: the server does not report this yet. The field and its shape
// below are a stand-in until the backend change that passes an unset
// gpu_layers to llama.cpp as auto reports what fit chose. Wire the real field
// name here (and only here) when it lands:
//
//   GET /api/system -> loaded_models[] -> AUTOFIT_FIELD
//     { gpu_layers: 30, layers: 40, moe_cpu_layers: 10 }
//
// gpu_layers   layers on the GPU
// layers       layers of the model
// moe_cpu_layers  layers whose MoE experts stay in system memory (0 or absent
//                 for a dense model, or when every expert is on the GPU)
export const AUTOFIT_FIELD = 'autofit'

const count = (v) => {
  const n = Number(v)
  return Number.isInteger(n) && n >= 0 ? n : null
}

/**
 * The reading of one loaded model, or null when the entry has none or it does
 * not make sense: { gpuLayers, layers, moeCpuLayers }.
 */
export function readAutofit(entry) {
  const raw = entry?.[AUTOFIT_FIELD]
  if (!raw || typeof raw !== 'object') return null
  const gpuLayers = count(raw.gpu_layers)
  const layers = count(raw.layers)
  if (gpuLayers === null || !layers || gpuLayers > layers) return null
  const moe = count(raw.moe_cpu_layers) || 0
  return { gpuLayers, layers, moeCpuLayers: Math.min(moe, layers) }
}

/** The reading of a model in the loaded_models list of GET /api/system, or null. */
export function autofitOf(loadedModels, model) {
  if (!model || !Array.isArray(loadedModels)) return null
  return readAutofit(loadedModels.find(m => m?.id === model))
}

/**
 * The i18n key and values of the line that says what fit decided, in the
 * `models` namespace: "Auto: 30/40 layers on the GPU, experts of 10 layers in
 * system memory."
 */
export function autofitWords(fit) {
  if (!fit) return null
  const values = { gpu: fit.gpuLayers, total: fit.layers, moe: fit.moeCpuLayers }
  if (fit.gpuLayers === 0) return { key: 'placement.autofit.cpu', values }
  const all = fit.gpuLayers === fit.layers
  if (fit.moeCpuLayers > 0) return { key: all ? 'placement.autofit.allMoe' : 'placement.autofit.someMoe', values }
  return { key: all ? 'placement.autofit.all' : 'placement.autofit.some', values }
}
