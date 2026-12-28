// The previous versions the server keeps (GET /api/previous-versions), as pure
// functions so the unit tests drive them without a browser. An item is
//
//   { kind: 'backend'|'model', name, current, version, replaced_at, change_id,
//     newer, size, held, available, reason, download, download_size,
//     config_edited, nodes: [{ node_name, state }] }
//
//   change_id  the job that replaced the version: the entry of the history
//   newer      a roll back replaced it, so going to it undoes that roll back
//   available  the server can go back to it now

// The kept versions a person can go back to, by the job that replaced them.
export function rollbacksByChange(items) {
  const out = new Map()
  for (const it of items || []) if (it.available && it.change_id) out.set(it.change_id, it)
  return out
}

// The kept version that the change of a history item replaced, or null. The
// kind and the name are compared too, so a server that reuses an id cannot put
// the button on another entry. The name of an update-run item of a library
// backend carries its source ("source/name").
export function rollbackOf(item, byChange) {
  const jobID = item.source?.job_id || item.source?.jobID
  const kept = jobID && byChange ? byChange.get(jobID) : null
  if (!kept || kept.kind !== item.kind) return null
  const names = [item.name, item.source?.name, item.source?.id].filter(Boolean)
  return names.some(n => n === kept.name || n.endsWith(`/${kept.name}`)) ? kept : null
}

// The nodes that keep the version they have, by the reason.
export function nodesLeft(kept) {
  const out = { older_worker: [], unreachable: [], none: [] }
  for (const n of kept?.nodes || []) if (out[n.state]) out[n.state].push(n.node_name || n.node_id)
  return Object.entries(out).filter(([, names]) => names.length > 0).map(([state, names]) => ({ state, names }))
}

const REASONS = ['busy', 'files_missing', 'files_shared', 'backend_missing', 'no_record', 'installs_disabled', 'no_node']

// The key of the words that say why a kept version cannot be put back.
export function reasonKey(reason) {
  return REASONS.includes(reason) ? reason : 'other'
}
