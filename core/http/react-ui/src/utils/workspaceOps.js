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

// deleteEntries moves the entries to the Trash one by one, then reads the
// Trash and returns the revisions that undo the deletes, newest first. api is
// the files API (remove, trash). A failed delete throws; the entries before it
// stay deleted.
export async function deleteEntries(api, list) {
  for (const e of list) await api.remove(e.path)
  const tr = await api.trash()
  const gone = new Set(list.map(e => e.path))
  const revs = []
  for (const entry of tr.entries || []) {
    if ((entry.paths || []).some(p => gone.has(p))) {
      revs.push(entry.rev)
      for (const p of entry.paths || []) gone.delete(p)
    }
    if (gone.size === 0) break
  }
  return revs
}
