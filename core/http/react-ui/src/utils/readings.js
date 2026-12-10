// The value states of a reading, so that no cell, tile or chart depends on
// whether there is data. Every reading is one of:
//   live        measured now
//   idle        a rate with nothing generating now: the last measured rate, with its age
//   quiet       the machine was watched and generated nothing in the hour: 0
//   stale       it reported this in the last hour and not now: the last value
//   offline     the machine is gone: the last value, when there is one
//   unreported  the machine does not send it: a dash
//   loading     the history is not read yet: nothing, not even a dash
// No React here, so the unit tests read it.

export const WINDOW_MS = 3_600_000
// A heartbeat older than this is worth saying.
export const LATE_MS = 60_000

const KEYS = ['tps', 'watts', 'gpu', 'vram', 'ram']

// What a history (readHistory, or a series of readBatch) says about each of
// its readings: `last` is the latest value (for the rate, the latest above
// zero), `seen` whether there is any value at all, and `untimed` whether
// something ran that could not be rated.
export function summarizeHistory(history) {
  if (!history) return history === null ? summarizeHistory({ points: [] }) : undefined
  const last = {}
  const seen = {}
  for (const key of KEYS) {
    last[key] = history.last?.[key] ?? null
    seen[key] = Boolean(last[key])
  }
  let untimed = false
  for (const point of history.points) {
    untimed ||= point.untimed
    for (const key of KEYS) {
      const value = point[key]
      if (value === null || value === undefined) continue
      seen[key] = true
      if (!history.last && (key !== 'tps' || value > 0)) last[key] = { value, ts: point.ts }
    }
  }
  return { last, seen, untimed }
}

// One reading. `live` is the value of now (null when there is none), `summary`
// comes from summarizeHistory (undefined while the history is not read),
// `down` says that the machine does not answer and `lastSeen` is when it last
// reported.
//
// An old value of a machine that stopped reporting is never younger than that
// report: a point of the history is stamped with the end of its interval, which
// is after the heartbeat that made it.
export function readingOf({ key, live = null, summary, down = false, lastSeen = null, now = Date.now() }) {
  let last = summary?.last?.[key] ?? null
  const silentSince = Number.isFinite(lastSeen) && (down || now - lastSeen > LATE_MS) ? lastSeen : null
  if (last && silentSince !== null && last.ts > silentSince) last = { ...last, ts: silentSince }
  if (down) return { state: 'offline', value: last?.value ?? null, ts: last?.ts ?? null }
  const rate = key === 'tps'
  if (live !== null && (!rate || live > 0)) return { state: 'live', value: live, ts: null }
  if (!summary) return { state: 'loading', value: null, ts: null }
  if (last) return { state: rate ? 'idle' : 'stale', value: last.value, ts: last.ts }
  // An hour of zeros is a machine that did nothing. Zeros beside work that
  // gave no timing are not: its rate is not known.
  if (rate && summary.seen.tps && !summary.untimed) return { state: 'quiet', value: 0, ts: null }
  return { state: 'unreported', value: null, ts: null }
}

export const isDim = reading => reading.state !== 'live' && reading.state !== 'quiet'

// The age of a reading as a key under cluster:age and its values.
export function ageOf(ts, now = Date.now()) {
  const ms = Math.max(0, now - ts)
  if (ms < 60_000) return { key: 'underMinute' }
  // Whole units that have passed, as the header of a worker counts them.
  if (ms < WINDOW_MS) return { key: 'minutes', n: Math.floor(ms / 60_000) }
  return { key: 'hours', n: Math.floor(ms / WINDOW_MS) }
}

export function ageText(ts, t, now = Date.now()) {
  const { key, n } = ageOf(ts, now)
  return t(`cluster:age.${key}`, { n })
}

// The line under a value. `live` names what a live value says there.
export function stateText(reading, t, { live, now = Date.now() } = {}) {
  switch (reading.state) {
    case 'live': return live ?? t('cluster:age.now')
    case 'idle':
    case 'stale': return ageText(reading.ts, t, now)
    case 'offline': return reading.ts === null ? t('cluster:reading.offline') : ageText(reading.ts, t, now)
    case 'quiet': return t('cluster:reading.quiet')
    case 'unreported': return t('cluster:reading.unreported')
    default: return ''
  }
}

// A round top for the scale of a chart.
export function niceMax(value, floor = 10) {
  if (!(value > floor)) return floor
  const unit = 10 ** Math.floor(Math.log10(value))
  return [1, 2, 2.5, 4, 5, 10].map(m => m * unit).find(top => top >= value)
}

// The highest value of one reading over some histories.
export function peakOf(histories, key) {
  let peak = 0
  for (const history of histories) {
    for (const point of history?.points || []) if (point[key] > peak) peak = point[key]
  }
  return peak
}

// The bars of a list graph: one slot for each `step` of the last hour, oldest
// first, with the highest value that falls in it, or null where the machine
// was not seen. The place of a bar is its time.
export function barSlots(history, key, now = Date.now(), step = 90_000) {
  const count = Math.round(WINDOW_MS / step)
  const slots = Array.from({ length: count }, () => null)
  const end = Math.ceil(now / step)
  for (const point of history?.points || []) {
    const value = point[key]
    // A point of a frontend whose clock is ahead belongs to the newest slot.
    const i = count - 1 - Math.max(0, end - Math.ceil(point.ts / step))
    if (i < 0 || value === null || value === undefined) continue
    slots[i] = Math.max(slots[i] ?? 0, value)
  }
  return slots
}

// The runs of a chart: points of its window (the last hour by default) with a
// value and no hole in time between them. A line never crosses a hole.
export function chartRuns(points, key, now = Date.now(), interval = 30_000, windowMs = WINDOW_MS) {
  const runs = []
  let run = []
  let last = null
  for (const point of points || []) {
    if (point.ts < now - windowMs) continue
    const value = point[key]
    const missing = value === null || value === undefined
    if (run.length && (missing || point.ts - last > interval * 2.5)) { runs.push(run); run = [] }
    if (!missing) run.push(point)
    last = point.ts
  }
  if (run.length) runs.push(run)
  return runs
}

// The point whose interval holds the time `at`, or null.
export function pointAt(points, at, interval = 30_000) {
  return (points || []).find(point => point.ts >= at && point.ts - interval < at) ?? null
}
