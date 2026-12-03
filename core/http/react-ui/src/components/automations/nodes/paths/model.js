// A Paths step: the run goes down the first path whose conditions hold, or
// down "Anything else". It takes the first segment of each path its
// conditions read, and each path gives what came in as one record. An input
// read by its fields takes any value: a record, or a list of records.
export const ELSE = 'else'

export function pathInputs(config) {
  const out = []
  const at = new Map()
  for (const p of config?.paths || []) {
    for (const c of p.when || []) {
      const [head, ...rest] = String(c.path || '').split('.')
      if (!head) continue
      const type = rest.length ? 'any' : c.type || 'text'
      if (!at.has(head)) { at.set(head, out.length); out.push({ path: head, type }); continue }
      const f = out[at.get(head)]
      if (f.type !== type) f.type = 'any'
    }
  }
  return out
}

export default {
  kind: 'paths',
  icon: 'git-branch',
  label: 'automations.kinds.paths',
  create: () => ({ config: { paths: [{ id: 'a', label: '', when: [] }], else: true } }),
  autoLinks: true,
  // The editor keeps a condition that has no field yet; the server takes none.
  clean: (config) => {
    if (!config.paths) return config
    const named = (when) => (when || []).filter((c) => c.path?.trim()).map((c) => ({ ...c, path: c.path.trim() }))
    return { ...config, paths: config.paths.map((p) => ({ ...p, when: named(p.when) })) }
  },
  ports: (step) => {
    const c = step.config || {}
    const gives = (c.paths || []).filter((p) => p.id && p.id !== ELSE).map((p) => ({ path: p.id, type: 'record', label: p.label || '', path_of: true }))
    if (c.else) gives.push({ path: ELSE, type: 'record', label: '', else: true })
    return { takes: pathInputs(c), gives }
  },
}
