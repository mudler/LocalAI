// What a loaded llama.cpp model detected and decided about LocalAI's speed
// patches: the engine_defaults object of its entry in loaded_models of
// GET /system (documented in docs/content/reference/system-info.md).
//
//   devices[]   name, backend (CUDA, ROCm, Metal, Vulkan, CPU), memory
//               (shared | separate), generation (may be empty)
//   switches[]  option, state (on | off | not_used), set_by (default | model |
//               maximum | environment), detail (depends on the option, see
//               DETAILS); maximum: the Maximum level of its speed row turned
//               it on for this device
//   drafting    only with a drafter: mode (auto | adaptive | fixed | off),
//               set_by (default | model | flag), types[], n_max, p_min,
//               p_min_set_by (auto | model | default),
//               max_streams (absent without paged serving), max_streams_set_by
//               (auto | model | default)
//   prompt_cache  the RAM prompt cache of the load: ram_mib, queue_mib,
//               set_by (auto | model); absent when the cache is off
//
// A missing object (older backend, other engine, model not loaded) or a switch
// missing from the list is unknown, and the editor shows the schema's words.
export const DEFAULTS_FIELD = 'engine_defaults'

const STATES = ['on', 'off', 'not_used']
const SOURCES = ['default', 'model', 'maximum', 'environment']
const MEMORY = ['shared', 'separate']

const text = (v) => (typeof v === 'string' ? v.trim() : '')

// What `detail` means, per switch. Any other detail is ignored.
const WEIGHT_TYPE = /^(?=.*\d)[a-z0-9_]+$/i
const DETAILS = {
  // The weight types Automatic limits the patch to.
  localai_moe_group_small: (detail) => {
    const types = detail.split(',').map(x => x.trim()).filter(Boolean)
    return types.every(x => WEIGHT_TYPE.test(x)) ? { types: types.map(x => x.toUpperCase()).sort() } : {}
  },
  // Why the patch is not used.
  localai_drop_page_cache: (detail) => (detail === 'mmap' ? { reason: 'mmap' } : {}),
}

const DRAFT_MODES = ['auto', 'adaptive', 'fixed', 'off']
const DRAFT_SOURCES = ['default', 'model', 'flag']
const STREAM_SOURCES = ['auto', 'model', 'default']

function readDrafting(raw) {
  if (!DRAFT_MODES.includes(raw?.mode) || !DRAFT_SOURCES.includes(raw.set_by)) return null
  return {
    mode: raw.mode,
    setBy: raw.set_by,
    types: Array.isArray(raw.types) ? raw.types.map(text).filter(Boolean) : [],
    nMax: Number(raw.n_max) || 0,
    pMin: Number.isFinite(raw.p_min) ? raw.p_min : null,
    pMinSetBy: STREAM_SOURCES.includes(raw.p_min_set_by) ? raw.p_min_set_by : '',
    maxStreams: Number.isInteger(raw.max_streams) && raw.max_streams >= 0 ? raw.max_streams : null,
    maxStreamsSetBy: STREAM_SOURCES.includes(raw.max_streams_set_by) ? raw.max_streams_set_by : '',
  }
}

const CACHE_SOURCES = ['auto', 'model']

function readPromptCache(raw) {
  const ram = Number(raw?.ram_mib)
  if (!Number.isInteger(ram) || ram <= 0 || !CACHE_SOURCES.includes(raw.set_by)) return null
  const queue = Number(raw.queue_mib)
  return { ramMiB: ram, queueMiB: Number.isInteger(queue) && queue >= 0 ? queue : 0, setBy: raw.set_by }
}

/** The report of one loaded model: { devices, switches: Map, drafting, promptCache }, or null. */
export function readEngineDefaults(entry) {
  const raw = entry?.[DEFAULTS_FIELD]
  if (!raw || typeof raw !== 'object') return null
  const devices = (Array.isArray(raw.devices) ? raw.devices : [])
    .filter(d => text(d?.name) || text(d?.backend))
    .map(d => ({
      name: text(d.name) || text(d.backend),
      backend: text(d.backend),
      memory: MEMORY.includes(d.memory) ? d.memory : '',
      generation: text(d.generation),
    }))
  const switches = new Map()
  for (const s of Array.isArray(raw.switches) ? raw.switches : []) {
    if (!text(s?.option) || !STATES.includes(s.state) || !SOURCES.includes(s.set_by)) continue
    const option = text(s.option)
    const detail = DETAILS[option]?.(text(s.detail)) ?? {}
    switches.set(option, { state: s.state, setBy: s.set_by, types: detail.types ?? [], reason: detail.reason ?? '' })
  }
  const drafting = readDrafting(raw.drafting)
  const promptCache = readPromptCache(raw.prompt_cache)
  return devices.length || switches.size || drafting || promptCache ? { devices, switches, drafting, promptCache } : null
}

/** The report of a model in the loaded_models list of GET /system, or null. */
export function engineDefaultsOf(loadedModels, model) {
  if (!model || !Array.isArray(loadedModels)) return null
  return readEngineDefaults(loadedModels.find(m => m?.id === model))
}

/** The size in MiB the backend picked for a prompt cache left on Automatic, or null when unknown. */
export function autoPromptCacheMiB(report) {
  return report?.promptCache?.setBy === 'auto' ? report.promptCache.ramMiB : null
}

/** Whether any detected device is a GPU, so the words can say "this GPU". */
export function hasGpuDevice(report) {
  return Boolean(report?.devices.some(d => d.backend.toUpperCase() !== 'CPU'))
}

/**
 * What the report says about one switch, or null when it says nothing:
 *   { kind: 'unused', reason? }         nothing here for the patch to change
 *   { kind: 'environment', state }      fixed by a server variable
 *   { kind: 'maximum', state }          the Maximum level of its row turned
 *                                       it on for this device
 *   { kind: 'auto', state, types }      what Automatic does on this hardware
 *   { kind: 'model' }                   the model set it, so what Automatic
 *                                       would do was not reported
 */
export function switchReport(report, option) {
  const s = report?.switches.get(option)
  if (!s) return null
  if (s.state === 'not_used') return s.reason ? { kind: 'unused', reason: s.reason } : { kind: 'unused' }
  if (s.setBy === 'environment') return { kind: 'environment', state: s.state }
  if (s.setBy === 'model') return { kind: 'model' }
  if (s.setBy === 'maximum') return { kind: 'maximum', state: s.state }
  return { kind: 'auto', state: s.state, types: s.types }
}

/** The items for this hardware first, and the ones it does not use apart. */
export function splitSwitches(report, items) {
  const unused = items.filter(i => switchReport(report, i.option)?.kind === 'unused')
  return { relevant: items.filter(i => !unused.includes(i)), unused }
}

/** How many of the items the loaded model runs, leaves off and does not use. */
export function countSwitches(report, items) {
  const out = { on: 0, off: 0, unused: 0 }
  for (const i of items) {
    const state = report?.switches.get(i.option)?.state
    if (state === 'on') out.on++
    else if (state === 'off') out.off++
    else if (state === 'not_used') out.unused++
  }
  return out
}
