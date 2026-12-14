// What llama.cpp's memory fit decided for a loaded model: how many layers went
// to the GPU, how many of those keep their MoE experts in system memory, why
// the fit gave up, and whether the model is read from the SSD (disk streaming).
//
// The server reports it in GET /system, in the memory_fit object of each entry
// of loaded_models (core/schema MemoryFit, documented in
// docs/content/reference/system-info.md):
//
//   status              off | unchanged | adjusted | failed | error
//   reason              llama.cpp's message when the fit gave up
//   auto_layers         gpu_layers was left to the fit
//   gpu_layers          layers on the GPU
//   total_layers        layers of the model (the output layer counts as one)
//   expert_host_layers  GPU layers whose experts stay in system memory
//   fit_stream          the disk streaming mode in force: off | auto | on
//   moe_cache_mib       GPU cache for the experts in system memory
//   moe_cache_auto      the cache size was chosen by fit_stream, not set
//   host_weights_mib    what the load needs in system memory (-1: not measured)
//   ram_avail_mib       RAM available to the backend (-1: unknown)
//   streaming           the experts are read from the SSD as needed
//   stream_reasons      the backend's own log lines on why; English, so they
//                       are not shown (the numbers above say it)
//
// Only the llama.cpp backend reports it. An entry without it, or with a status
// this file does not know, reads as nothing.
export const AUTOFIT_FIELD = 'memory_fit'

const STATUSES = ['off', 'unchanged', 'adjusted', 'failed', 'error']

// A whole number of at least 0, else null (the backend sends -1 for "not
// measured" and leaves a field out when it has none).
const count = (v) => {
  if (typeof v === 'boolean' || v === null || v === '') return null
  const n = Number(v)
  return Number.isInteger(n) && n >= 0 ? n : null
}

/**
 * The reading of one loaded model, or null when the entry has none:
 *   { status, reason, auto, gpuLayers, layers, moeCpuLayers,
 *     fitStream, streaming, hostMiB, ramMiB, cacheMiB, cacheAuto }
 * gpuLayers, layers and moeCpuLayers are null when the counts do not make
 * sense (more layers on the GPU than the model has). The MiB values are null
 * when not measured.
 */
export function readAutofit(entry) {
  const raw = entry?.[AUTOFIT_FIELD]
  if (!raw || typeof raw !== 'object' || !STATUSES.includes(raw.status)) return null
  const gpu = count(raw.gpu_layers)
  const total = count(raw.total_layers)
  const sane = gpu !== null && total !== null && total > 0 && gpu <= total
  const mode = ['off', 'auto', 'on'].includes(raw.fit_stream) ? raw.fit_stream : ''
  return {
    status: raw.status,
    reason: typeof raw.reason === 'string' ? raw.reason.trim() : '',
    auto: raw.auto_layers === true,
    gpuLayers: sane ? gpu : null,
    layers: sane ? total : null,
    moeCpuLayers: sane ? Math.min(count(raw.expert_host_layers) || 0, total) : null,
    fitStream: mode,
    streaming: raw.streaming === true,
    hostMiB: count(raw.host_weights_mib),
    ramMiB: count(raw.ram_avail_mib),
    cacheMiB: count(raw.moe_cache_mib),
    cacheAuto: raw.moe_cache_auto === true,
  }
}

/** The reading of a model in the loaded_models list of GET /system, or null. */
export function autofitOf(loadedModels, model) {
  if (!model || !Array.isArray(loadedModels)) return null
  return readAutofit(loadedModels.find(m => m?.id === model))
}

/**
 * The i18n key and values of the line that says what the fit decided for a
 * model on Auto, in the `models` namespace: "Auto: 30/40 layers on the GPU,
 * experts of 10 layers in system memory." When the fit gave up, the line says
 * so with llama.cpp's reason. Null when there is nothing to say: nothing was
 * reported, the fit is off, or the model was not loaded on Auto (a report of a
 * placement set by hand is not what Auto does).
 */
export function autofitWords(fit) {
  if (!fit || !fit.auto || fit.status === 'off') return null
  if (fit.status === 'failed' || fit.status === 'error') {
    const key = `placement.autofit.${fit.status}`
    return fit.reason
      ? { key, values: { reason: fit.reason } }
      : { key: `${key}NoReason`, values: {} }
  }
  if (fit.layers === null) return null
  const values = { gpu: fit.gpuLayers, total: fit.layers, moe: fit.moeCpuLayers }
  if (fit.gpuLayers === 0) return { key: 'placement.autofit.cpu', values }
  const all = fit.gpuLayers === fit.layers
  if (fit.moeCpuLayers > 0) return { key: all ? 'placement.autofit.allMoe' : 'placement.autofit.someMoe', values }
  return { key: all ? 'placement.autofit.all' : 'placement.autofit.some', values }
}

/** A size in MiB as the words of the line: "47.0 GiB", "512 MiB". */
export function mibLabel(mib) {
  return mib >= 1024 ? `${(mib / 1024).toFixed(1)} GiB` : `${mib} MiB`
}

/**
 * The i18n keys and values of the callout that says the model is read from the
 * SSD, in the `models` namespace, or null when it is not (or the mode is off,
 * which never streams). The text is the parts `lead`, `cache` and `slow`, one
 * sentence each, in this order:
 *   { lead: { key, values }, cache: { key, values } | null, slow: key }
 * The lead names the cause: the model does not fit in system memory (with the
 * numbers when the backend measured them), or the mode is set to On.
 */
export function streamingWords(fit) {
  if (!fit || !fit.streaming || fit.fitStream === 'off') return null
  const measured = fit.hostMiB !== null && fit.ramMiB !== null
  const values = measured ? { need: mibLabel(fit.hostMiB), avail: mibLabel(fit.ramMiB) } : {}
  // On streams a model that fits too; say so, not that it is too big.
  const forced = fit.fitStream === 'on' && (!measured || fit.hostMiB <= fit.ramMiB)
  const lead = forced
    ? { key: 'placement.streaming.on', values: {} }
    : measured
      ? { key: 'placement.streaming.noFit', values }
      : { key: 'placement.streaming.plain', values: {} }
  const cache = fit.cacheMiB > 0
    ? { key: 'placement.streaming.cache', values: { size: mibLabel(fit.cacheMiB) } }
    : null
  return { lead, cache, slow: 'placement.streaming.slow' }
}
