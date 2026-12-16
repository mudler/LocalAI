// One shared reading of loaded_models in GET /system, for every part of a page
// that shows what a loaded model reports. It reads when a part appears, when
// asked, and for a short while after a model's configuration was saved. It
// does not poll otherwise.
export const POLL_INTERVAL_MS = 2000
export const POLL_TIMEOUT_MS = 60000
// Once the model is gone (it is reloading), wait this long from then for it to
// come back: a big model can take minutes to load.
export const RELOAD_TIMEOUT_MS = 300000

// What of one model's entry a reload can change; null when it is not loaded.
function reportOf(list, model) {
  const entry = list?.find(m => m?.id === model)
  return entry ? JSON.stringify([entry.engine_defaults ?? null, entry.memory_fit ?? null]) : null
}

export function createLoadedModelStore({
  read,
  setTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = (id) => clearTimeout(id),
  now = () => Date.now(),
}) {
  const listeners = new Set()
  let list = null
  let pending = null
  let started = 0
  let applied = 0
  let watching = null
  let timer = null

  // Callers share the request in flight. `fresh` starts a new one, for a
  // reading that must be newer than a change just made.
  function refresh({ fresh = false } = {}) {
    if (pending && !fresh) return pending
    const seq = ++started
    const request = Promise.resolve()
      .then(read)
      .then(info => {
        // An older answer that arrives late is dropped.
        if (seq < applied || !Array.isArray(info?.loaded_models)) return
        applied = seq
        list = info.loaded_models
        listeners.forEach(fn => fn())
      })
      .catch(() => { /* no reading: what was known stays */ })
      .finally(() => { if (pending === request) pending = null })
    pending = request
    return request
  }

  function stopTimer() {
    if (timer !== null) clearTimer(timer)
    timer = null
  }

  // One step of the watch: read, stop on a new report, else wait and repeat.
  async function poll(watch, fresh) {
    stopTimer()
    await refresh({ fresh })
    if (watching !== watch) return
    const report = reportOf(list, watch.model)
    if (report === null) {
      // It was loaded when the save happened: it is reloading, not stopped.
      if (!watch.gone && watch.before !== null) watch.until = Math.max(watch.until, now() + RELOAD_TIMEOUT_MS)
      watch.gone = true
    } else if (watch.gone || report !== watch.before) watching = null
    if (watching && now() >= watch.until) watching = null
    if (!watching || listeners.size === 0) return
    stopTimer()
    timer = setTimer(() => { timer = null; poll(watch, false) }, POLL_INTERVAL_MS)
  }

  return {
    snapshot: () => list,
    refresh,
    subscribe(fn) {
      listeners.add(fn)
      if (watching && timer === null && now() < watching.until) poll(watching, false)
      else refresh()
      return () => {
        listeners.delete(fn)
        if (listeners.size === 0) stopTimer()
      }
    },
    // Call after the configuration of a model was saved.
    watch(model) {
      if (!model) return
      watching = { model, before: reportOf(list, model), gone: false, until: now() + POLL_TIMEOUT_MS }
      poll(watching, true)
    },
  }
}
