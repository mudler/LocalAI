// The disk prompt cache of one worker, as logic: the `prompt_cache` of
// GET /api/nodes/{id}/reclaim (core/services/nodes/worker_prompt_cache.go).

const MIB = 1024 ** 2
const MAX_MIB = 2 ** 30

// What a save of the low mark field sends: undefined when nothing changed,
// null when the text is not a mark. An empty field removes the override.
export function lowMarkPatch(text, override) {
  const v = String(text).trim()
  if (v === '') return override ? { low_free_mib: null } : undefined
  if (!/^\d+$/.test(v)) return null
  const n = Number(v)
  if (n < 1 || n > MAX_MIB) return null
  return n === override ? undefined : { low_free_mib: n }
}

// Where the mark in force comes from: node, cluster or automatic.
export function lowMarkSource(cache) {
  if (cache?.low_free_override_mib) return 'node'
  return cache?.cluster_low_free_mib ? 'cluster' : 'automatic'
}

// True while the worker reports another mark than the one set for it.
export function lowMarkWaiting(cache) {
  const set = cache?.low_free_override_mib
  const seen = cache?.status?.low_watermark_bytes
  return Boolean(cache?.reported && cache.enabled && set && seen && seen !== set * MIB)
}
