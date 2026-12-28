// The records of the backend processes (GET /api/backend-runs), as the log
// viewer and the Overview use them. Pure, and no words here.
//
// How a process ended is what the server recorded, never a guess:
//   running   it runs
//   stopped   LocalAI stopped it; stop_reason says why
//   exited    it ended by itself, with code 0, or somebody asked it to end
//   crashed   an error code, or a signal that LocalAI did not send
//   unknown   nobody saw the end

const LOCAL = '' // the key of this server among the workers

export const nodeOf = run => run.node_id || LOCAL
const startOf = run => Date.parse(run.started_at)
const endOf = run => Date.parse(run.ended_at || run.started_at)
export const newestFirst = runs => [...runs].sort((a, b) => startOf(b) - startOf(a))

// A replica is one process after another, and each has its own order.
const processOf = run => `${nodeOf(run)}\n${run.process}`

// The reasons that have a sentence. A newer worker can send another one.
const REASONS = new Set(['unload', 'idle', 'busy', 'memory', 'limit', 'group', 'evicted', 'failed_load', 'replaced', 'backend_change', 'worker_serves', 'shutdown'])

// The key and the values of the sentence that says how a process ended.
export function endingOf(run) {
  switch (run.status) {
    case 'crashed':
      if (run.signal) return { key: 'crashedSignalName', values: { signal: run.signal } }
      if (run.signaled) return { key: 'crashedSignal', values: {} }
      if (typeof run.exit_code === 'number') return { key: 'crashedCode', values: { code: run.exit_code } }
      return { key: 'crashed', values: {} }
    case 'stopped':
      return { key: REASONS.has(run.stop_reason) ? `stopped.${run.stop_reason}` : 'stopped.other', values: {} }
    case 'exited':
      if (run.signal) return { key: 'exitedSignal', values: { signal: run.signal } }
      return { key: 'exited', values: {} }
    case 'running':
      return { key: 'running', values: {} }
    default:
      return { key: 'unknown', values: {} }
  }
}
export const endingText = (t, run) => { const { key, values } = endingOf(run); return t(`logs.run.${key}`, values) }

// The starts and ends to draw between the lines:
//   [{ key, kind: 'start' | 'end', ms, run, source, earlier }]
// `earlier` says that a newer process took the place of this one.
//
// Only the last lines of a log are kept. A process that ended before the first
// of them is left out, unless it is the newest one: a process that printed
// nothing is told by its record alone. The end stands after the last line of its
// process, because a line can be read a moment after the process is gone.
export function runEvents(runs, linesBySource) {
  const newest = new Map()
  for (const run of newestFirst(runs)) if (!newest.has(processOf(run))) newest.set(processOf(run), run)
  const out = []
  for (const [source, lines] of Object.entries(linesBySource)) {
    const own = runs.filter(r => (nodeOf(r) || 'server') === source)
    if (own.length === 0) continue
    const span = new Map()
    for (const l of lines) {
      if (!l.run) continue
      const s = span.get(l.run)
      if (s) s.last = Math.max(s.last, l.ms)
      else span.set(l.run, { first: l.ms, last: l.ms })
    }
    const from = lines.length > 0 ? lines[0].ms : Infinity
    for (const run of own) {
      const last = newest.get(processOf(run)) === run
      const lived = span.get(run.id)
      if (!last && !lived && !(endOf(run) >= from)) continue
      const event = { run, source, earlier: !last }
      out.push({ ...event, key: `s${run.id}`, kind: 'start', ms: Math.min(startOf(run), lived?.first ?? Infinity) })
      if (run.status !== 'running') out.push({ ...event, key: `e${run.id}`, kind: 'end', ms: Math.max(endOf(run), lived?.last ?? 0) })
    }
  }
  return out.sort((a, b) => a.ms - b.ms)
}

// Both clocks can be wrong by this much (see loadFailure.js).
const SLACK = 5_000

// The crash that ended a failed load, or null.
export const crashOfLoad = (runs, outcome) => (outcome?.status !== 'failed' ? null
  : newestFirst(runs).find(r => r.status === 'crashed' && r.model === outcome.model && nodeOf(r) === (outcome.node_id || LOCAL)
    && endOf(r) >= Date.parse(outcome.started_at) - SLACK && endOf(r) <= Date.parse(outcome.ended_at) + SLACK) || null)

const HOUR_MS = 3_600_000
export const REPEATED = 3 // crashes in an hour that need a person although the model runs again

// The models that need a person because a backend crashed:
//   [{ model, crashes, run, repeated, down }]
// `crashes` are the ones that nobody put aside, the newest first, and `run` is
// the newest. `down` says that nothing runs in its place. A model that runs again
// after one crash needs nobody. A crash that ended a load is told by the failed
// load.
export function crashesNeedingYou(runs, outcomes = [], now = Date.now()) {
  const models = new Map()
  for (const run of newestFirst(runs)) {
    if (run.model_removed) continue
    if (!models.has(run.model)) models.set(run.model, [])
    models.get(run.model).push(run)
  }
  const out = []
  for (const [model, all] of models) {
    if (outcomes.some(o => o.model === model && o.status === 'failed' && (!o.dismissed || crashOfLoad([all[0]], o)))) continue
    const crashes = all.filter(r => r.status === 'crashed' && !r.dismissed)
    if (crashes.length === 0) continue
    const lately = crashes.filter(r => now - endOf(r) < HOUR_MS).length
    const down = all[0] === crashes[0] && !all.some(r => r.status === 'running')
    if (down || lately >= REPEATED) out.push({ model, crashes, run: crashes[0], repeated: lately >= REPEATED ? lately : 0, down })
  }
  return out
}
