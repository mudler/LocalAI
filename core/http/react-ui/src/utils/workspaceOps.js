// Pure helpers of the workspace page for changes that take a while on the
// server (a delete of a big folder, a move of many entries). The page hides
// the entries at once and lets the request run, so the list stays usable.

// visibleEntries returns entries without the ones whose path is in pending.
export function visibleEntries(entries, pending) {
  if (!pending || pending.size === 0) return entries
  return entries.filter(e => !pending.has(e.path))
}

// withPaths returns a new Set with paths added (add: true) or removed.
export function withPaths(set, paths, add) {
  const next = new Set(set)
  for (const p of paths) {
    if (add) next.add(p)
    else next.delete(p)
  }
  return next
}

// DELETE returns {deleted}, not a revision. Resolve Undo from the containing
// folder's recent history after a selection is deleted, without reading Trash.
// This lookup is best effort; failed lookups do not undo a successful delete.
export async function deleteEntries(api, list, live = () => true) {
  const gone = new Set()
  for (const e of list) {
    if (!live()) return []
    await api.remove(e.path)
    gone.add(e.path)
  }
  if (!gone.size || !live()) return []
  const parent = list[0].path.slice(0, list[0].path.lastIndexOf('/')) || '/'
  try {
    const history = await api.history(parent, Math.min(200, Math.max(50, list.length)))
    const revs = []
    for (const entry of history.entries) {
      if (entry.ops.some(op => op.kind === 'delete' && gone.has(op.path))) {
        revs.push(entry.rev)
        for (const op of entry.ops) gone.delete(op.path)
      }
      if (!gone.size) break
    }
    // Never offer a single Undo for only part of the selection.
    return gone.size ? [] : revs
  } catch { return [] }
}

// visibleTrash returns the Trash entries without the ones whose revision is
// in hidden.
export function visibleTrash(trash, hidden) {
  if (!hidden || hidden.size === 0) return trash
  return trash.filter(e => !hidden.has(e.rev))
}

// undoAll reverts change sets, newest first, with api.undo.
export async function undoAll(api, revs, live = () => true) {
  for (const rev of [...revs].sort((a, b) => b - a)) {
    if (!live()) return false
    await api.undo(rev)
  }
  return true
}
