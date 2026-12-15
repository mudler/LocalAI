import { useCallback, useEffect, useRef, useState } from 'react'

// Runs one action over several add-ons as a sequence and keeps the state of
// each row: queued, working, done or failed with its words. One row failing
// never stops the others and never hides: its failure stays on its row until
// the person closes the run. The rows do not run together, because the owner
// takes one change of an add-on at a time and an unknown outcome of one must
// not hide behind the next.
//
// `step(tile)` does the work for one row and resolves { ok, message }. It may
// throw; that is a failed row.
export function useBulkRun() {
  const [run, setRun] = useState(null)
  const alive = useRef(true)
  const busy = useRef(false)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])

  const set = useCallback((value) => { if (alive.current) setRun(value) }, [])

  const start = useCallback(async (kind, tiles, step) => {
    if (busy.current || tiles.length === 0) return
    busy.current = true
    const status = Object.fromEntries(tiles.map(tile => [tile.id, { phase: 'queued', message: '' }]))
    set({ kind, ids: tiles.map(t => t.id), status: { ...status }, running: true })
    for (const tile of tiles) {
      status[tile.id] = { phase: 'working', message: '' }
      set({ kind, ids: tiles.map(t => t.id), status: { ...status }, running: true })
      let outcome
      try { outcome = await step(tile) } catch (e) { outcome = { ok: false, message: e && e.message ? String(e.message) : '' } }
      status[tile.id] = outcome && outcome.ok ? { phase: 'done', message: '' } : { phase: 'failed', message: (outcome && outcome.message) || '' }
      set({ kind, ids: tiles.map(t => t.id), status: { ...status }, running: true })
    }
    busy.current = false
    set({ kind, ids: tiles.map(t => t.id), status: { ...status }, running: false })
  }, [set])

  const dismiss = useCallback(() => { if (!busy.current) set(null) }, [set])
  return { run, start, dismiss }
}
