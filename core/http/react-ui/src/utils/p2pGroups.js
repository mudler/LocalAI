// Helpers of the Groups page (Swarm, P2P). Pure functions, so the unit tests
// run them without a browser.

// The kinds of resource in the order the matrix shows them. A kind the server
// adds later (folders, agents) still shows, after these.
export const KIND_ORDER = ['remote', 'federation', 'folder', 'agent']

// The rows of the matrix grouped by kind, each group in the order of
// KIND_ORDER (unknown kinds last, by name).
export function rowsByKind(rows) {
  const by = new Map()
  for (const r of rows || []) {
    if (!by.has(r.kind)) by.set(r.kind, [])
    by.get(r.kind).push(r)
  }
  const rank = (k) => { const i = KIND_ORDER.indexOf(k); return i < 0 ? KIND_ORDER.length : i }
  return [...by.entries()]
    .sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b))
    .map(([kind, list]) => ({ kind, rows: list }))
}

// Whether a row is assigned to a group.
export function isAssigned(row, groupId) {
  return !!row && Array.isArray(row.groups) && row.groups.includes(groupId)
}

// The matrix with one cell changed, for the page to show before the server
// answers. The server stays the authority: the page reads the matrix again.
export function withAssignment(matrix, kind, id, groupId, on) {
  return {
    ...matrix,
    rows: (matrix?.rows || []).map(r => {
      if (r.kind !== kind || r.id !== id) return r
      const rest = (r.groups || []).filter(g => g !== groupId)
      return { ...r, groups: on ? [...rest, groupId] : rest }
    }),
  }
}

// How many resources a group shares, from the matrix.
export function sharedCount(matrix, groupId) {
  return (matrix?.rows || []).filter(r => isAssigned(r, groupId)).length
}

// The peers that can be members: the active devices that are not workers or
// split nodes, which lend memory and see nothing.
export function memberCandidates(devices) {
  return (devices || []).filter(d => d.status !== 'revoked' && (d.kind === 'device' || d.kind === 'remote') && d.peer_id)
}
