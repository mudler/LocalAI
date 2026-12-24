import YAML from 'yaml'

const isMap = (v) => v !== null && typeof v === 'object' && !Array.isArray(v)

// Order of the keys of a map does not count, the order of a list does.
function same(a, b) {
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((v, i) => same(v, b[i]))
  if (isMap(a) && isMap(b)) {
    const keys = Object.keys(a)
    return keys.length === Object.keys(b).length && keys.every(k => Object.hasOwn(b, k) && same(a[k], b[k]))
  }
  return Object.is(a, b)
}

// The keys that differ between two parsed configs, by dotted path. A side that
// lacks the key has no `current` or `original` property, which null, a value a
// config can hold, could not say. A map that only one side has is one change.
export function configChanges(current, original, prefix = '') {
  const changes = []
  for (const key of [...new Set([...Object.keys(current), ...Object.keys(original)])].sort()) {
    const path = prefix + key
    const inCurrent = Object.hasOwn(current, key)
    const inOriginal = Object.hasOwn(original, key)
    if (inCurrent && inOriginal) {
      if (isMap(current[key]) && isMap(original[key])) {
        changes.push(...configChanges(current[key], original[key], `${path}.`))
        continue
      }
      if (same(current[key], original[key])) continue
    }
    const change = { path }
    if (inCurrent) change.current = current[key]
    if (inOriginal) change.original = original[key]
    changes.push(change)
  }
  return changes
}

// What the editor can do with an answer of GET /api/models/edit/:name:
// null when the answer says nothing about the original (an older frontend of
// a cluster), { reason } when it cannot be restored, else { changes }.
export function restoreState(data) {
  if (data?.original_config_missing) return { reason: data.original_config_missing }
  if (!data?.original_config) return null
  try {
    const current = YAML.parse(data.config)
    const original = YAML.parse(data.original_config)
    if (!isMap(current) || !isMap(original)) return { reason: 'unreadable' }
    const changes = configChanges(current, original)
    return changes.length > 0 ? { changes } : { reason: 'same' }
  } catch {
    return { reason: 'unreadable' }
  }
}
