import { readSummary as readWindowSummary } from './history.js'

// The one place that knows the shape of the optional telemetry a worker (or
// the single-mode server) reports. Every reader returns null for a value that
// is absent, never zero and never an estimate; the pages show an en dash for
// null. When the backend shape changes, change this file only.
//
// Sources:
//   a worker   GET /api/nodes (and /api/nodes/{id}) carries node.telemetry
//   a worker   GET /api/nodes/{id}/history?window=1h|6h|24h|7d
//   the days   GET .../history/daily?days=N (stored history, see history.js)
//   the list   GET /api/nodes/history?window=1h&step=90s: every worker in one
//              downsampled answer, with their sum (readBatch)
//   a worker   GET /api/nodes/{id}/models and /api/nodes/models carry tokens_per_second per entry
//   fleet      GET /api/nodes/summary (admin): the totals, see readSummary
//   this host  GET /api/resources carries telemetry (single mode)
//   this host  GET /system loaded_models[].tokens_per_second
//   this host  the local history path below (same point shape)
// Every field but sampled_at is omitted when unknown, and the whole object when
// nothing is known. Readings and the last hour are the frontends' memory.

export const NODE_HISTORY_WINDOW = '1h'
export const localHistoryPath = (window = NODE_HISTORY_WINDOW) => `/api/resources/history?window=${window}`
export const nodeHistoryPath = (id, window = NODE_HISTORY_WINDOW) => `/api/nodes/${encodeURIComponent(id)}/history?window=${window}`
export const localDailyPath = days => `/api/resources/history/daily?days=${days}`
export const nodeDailyPath = (id, days) => `/api/nodes/${encodeURIComponent(id)}/history/daily?days=${days}`
export const nodesDailyPath = days => `/api/nodes/history/daily?days=${days}`
// The width of one bar of the list graphs: 40 bars for the hour.
export const LIST_STEP_SECONDS = 90
export const NODES_HISTORY_PATH = `/api/nodes/history?window=${NODE_HISTORY_WINDOW}&step=${LIST_STEP_SECONDS}s`

// Generation below this rate is idle noise, so a watts-per-token figure
// derived from it would mean nothing.
export const TPS_FLOOR = 0.5
// Telemetry older than this is no longer a reading of now.
export const TELEMETRY_STALE_MS = 120_000
export const VRAM_HIGH_PERCENT = 90
export const TEMP_HIGH_C = 83

// The mark of a value the worker did not report: an en dash, never a zero.
export const NO_VALUE = '–'

export function numberOrNull(value) {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null
}

export const LIVE_POLL_MS = 5000

// A missing object identifies a legacy server. Keep an object for stale and
// incomplete windows so no consumer can fall back to a completed-request rate.
export function readLive(raw, now = Date.now(), down = false) {
  if (!raw || typeof raw !== 'object') return null
  const ts = Date.parse(raw.as_of)
  const age = now - ts
  const fresh = !down && Number.isFinite(ts) && age >= -LIVE_POLL_MS && age < 2 * LIVE_POLL_MS
  const complete = fresh && raw.coverage === 'complete' && raw.window_seconds === 10
  const count = value => fresh && Number.isSafeInteger(value) && value >= 0 ? value : null
  return {
    ts, fresh,
    output: complete ? numberOrNull(raw.output_tps) : null,
    perStream: complete ? numberOrNull(raw.per_stream_tps) : null,
    generating: count(raw.generating),
    inFlight: count(raw.in_flight),
  }
}

// A fixed slot per second prevents a chart line from bridging a missing sample.
export function liveMinute(points, end) {
  const byTime = new Map((points || []).map(p => [p.ts, p]))
  return Array.from({ length: 60 }, (_, i) => {
    const ts = end - (59 - i) * 1000
    return byTime.get(ts) ?? { ts, output: null, perStream: null, generating: null }
  })
}

const EMPTY = Object.freeze({
  live: null,
  tps: null, requestTps: null, promptTps: null, ttftP50: null, ttftP95: null, gpuPercent: null, watts: null, tempC: null, sampledAt: null,
})

// The telemetry of one source (a node, or the /system answer), every field null
// when absent. A down node, or a sample older than TELEMETRY_STALE_MS, reads as
// absent: an old number must not pass for a live one.
export function readTelemetry(source, { down = false, now = Date.now() } = {}) {
  const raw = source && typeof source === 'object' ? source.telemetry : null
  if (!raw || typeof raw !== 'object') return EMPTY
  const live = readLive(raw.live, now, down)
  const sampled = raw.sampled_at ? Date.parse(raw.sampled_at) : NaN
  if (down || (Number.isFinite(sampled) && now - sampled > TELEMETRY_STALE_MS)) return { ...EMPTY, live }
  return {
    live,
    tps: numberOrNull(raw.tokens_per_second),
    requestTps: numberOrNull(raw.request_tokens_per_second),
    promptTps: numberOrNull(raw.prompt_tokens_per_second),
    ttftP50: numberOrNull(raw.ttft_p50_ms),
    ttftP95: numberOrNull(raw.ttft_p95_ms),
    gpuPercent: numberOrNull(raw.gpu_utilization_percent),
    watts: numberOrNull(raw.power_watts),
    tempC: numberOrNull(raw.gpu_temperature_c),
    sampledAt: Number.isFinite(sampled) ? sampled : null,
  }
}

export function hasTelemetry(reading) {
  return Object.entries(reading).some(([key, value]) => key !== 'sampledAt' && value !== null)
}

// The median time to first token of one loaded model entry, in milliseconds.
export function readModelTtft(entry) {
  return numberOrNull(entry?.ttft_p50_ms)
}

// The tokens per second of one loaded model entry.
export function readModelTps(entry, now = Date.now()) {
  if (entry?.live) return readLive(entry.live, now)?.output ?? null
  return numberOrNull(entry?.tokens_per_second)
}

// Watt-hours per 1000 generated tokens, derived: watts / (tokens/s) is joules
// per token. Null unless both exist and the rate is above the floor.
export function energyPerKTokens(watts, tps) {
  if (numberOrNull(watts) === null || numberOrNull(tps) === null || tps < TPS_FLOOR) return null
  return ((watts / tps) * 1000) / 3600
}

export function wattsPerTps(watts, tps) {
  if (numberOrNull(watts) === null || numberOrNull(tps) === null || tps < TPS_FLOOR) return null
  return watts / tps
}

// A point time as epoch milliseconds: an RFC 3339 string, or a number of
// seconds or milliseconds.
function readTime(value) {
  if (typeof value === 'string') return Date.parse(value)
  if (typeof value === 'number' && Number.isFinite(value)) return value < 1e12 ? value * 1000 : value
  return NaN
}

function readPoint(point) {
  return {
    ts: readTime(point?.ts),
    tps: numberOrNull(point?.tokens_per_second),
    watts: numberOrNull(point?.power_watts),
    gpu: numberOrNull(point?.gpu_utilization_percent),
    vram: numberOrNull(point?.vram_used_percent),
    ram: numberOrNull(point?.ram_used_percent),
    untimed: Boolean(point?.untimed),
  }
}

// The history answer as points with short names; null when the answer is not
// the expected shape. A point keeps null for every value the worker did not
// report in that interval.
export function readHistory(answer) {
  if (!Array.isArray(answer?.points) && !Array.isArray(answer?.live)) return null
  const points = (Array.isArray(answer.points) ? answer.points : [])
    .map(readPoint)
    .filter(point => Number.isFinite(point.ts))
    .sort((a, b) => a.ts - b.ts)
  return {
    intervalSeconds: numberOrNull(answer.interval_seconds),
    ...(Array.isArray(answer.live) ? {
      live: answer.live.map(p => readLive(p, Date.parse(p?.as_of))).filter(p => p?.fresh),
    } : {}),
    points,
    // Whether the server keeps more than the hour, and what the window adds up to.
    ...(typeof answer.stored === 'boolean' ? { stored: answer.stored } : {}),
    ...(answer.summary ? { summary: readWindowSummary(answer.summary) } : {}),
  }
}

const LAST_KEYS = {
  tps: 'tokens_per_second', watts: 'power_watts', gpu: 'gpu_utilization_percent', vram: 'vram_used_percent', ram: 'ram_used_percent',
}

// One series of the batch answer: its downsampled points, and the latest value
// of each reading at the resolution of the full history.
function readSeries(raw, intervalSeconds) {
  const history = readHistory({ interval_seconds: intervalSeconds, points: raw?.points || [] })
  const last = {}
  for (const [key, field] of Object.entries(LAST_KEYS)) {
    const value = numberOrNull(raw?.last?.[field]?.value)
    const ts = readTime(raw?.last?.[field]?.ts)
    last[key] = value !== null && Number.isFinite(ts) ? { value, ts } : null
  }
  return { ...history, last }
}

// The batch history: { byNode: Map(id -> series), total: series }, or null.
export function readBatch(answer) {
  if (!answer || typeof answer !== 'object' || !answer.nodes) return null
  const interval = numberOrNull(answer.interval_seconds) || LIST_STEP_SECONDS
  return {
    byNode: new Map(Object.entries(answer.nodes).map(([id, raw]) => [id, readSeries(raw, interval)])),
    total: readSeries(answer.total, interval),
  }
}

// The answer of GET /api/nodes/summary as aggregates, or null. The two totals
// are omitted when no node reports them; `nodes` counts the healthy nodes.
export function readSummary(answer) {
  if (!answer || typeof answer !== 'object') return null
  const aggregates = {
    tps: numberOrNull(answer.total_tokens_per_second),
    watts: numberOrNull(answer.total_power_watts),
    powerReporting: numberOrNull(answer.power_reporting_nodes),
    nodes: numberOrNull(answer.nodes),
  }
  return Object.values(aggregates).some(value => value !== null) ? aggregates : null
}

// The nodes list is a bare array; anything else reads as no nodes.
export function readNodeList(data) {
  return Array.isArray(data) ? data : []
}

// The fleet totals of the strip. `rows` are node objects; aggregates, when the
// backend sends them, win only for legacy rates and power. A total is null when no worker
// reports the value.
export function fleetTelemetry(rows, aggregates = null, { isDown = () => false, now = Date.now() } = {}) {
  const workers = [...new Map(rows.filter(row => row.node_type !== 'agent').map(row => [row.id ?? row, row])).values()]
  const readings = workers.map(row => readTelemetry(row, { down: isDown(row), now }))
  const live = readings.some(reading => reading.live)
  // Even a fresh report for the preceding second covers a different window.
  const latest = readings.reduce((ts, r) => r.live?.fresh ? Math.max(ts, r.live.ts) : ts, -Infinity)
  let tps = null
  let watts = null
  let tpsReporting = 0
  let wattsReporting = 0
  // Watts per token are only meaningful over the workers that report both.
  let pairTps = 0
  let pairWatts = 0
  let pairs = 0
  // A worker without a rate that still has requests may be producing output.
  let unmeasuredBusy = false
  for (const reading of readings) {
    const current = reading.live?.ts === latest ? reading.live.output : null
    const output = live ? current : reading.tps
    if (output !== null) { tps = (tps ?? 0) + output; tpsReporting += 1 }
    else if (reading.live?.generating > 0 || reading.live?.inFlight > 0) unmeasuredBusy = true
    if (reading.watts !== null) { watts = (watts ?? 0) + reading.watts; wattsReporting += 1 }
    if (output !== null && reading.watts !== null) { pairTps += output; pairWatts += reading.watts; pairs += 1 }
  }
  const total = aggregates?.nodes ?? workers.length
  // The others being idle does not make the fleet idle.
  if (live && tps === 0 && unmeasuredBusy) tps = null
  return {
    liveTotal: live ? workers.length : null,
    tps: live ? tps : aggregates?.tps ?? tps,
    watts: aggregates?.watts ?? watts,
    tpsReporting,
    wattsReporting: aggregates?.powerReporting ?? wattsReporting,
    total,
    // From the aggregates when the backend sends them, else from the workers that report both.
    wattsPerTps: !live && aggregates?.watts != null && aggregates?.tps != null ? wattsPerTps(aggregates.watts, aggregates.tps) : (pairs > 0 ? wattsPerTps(pairWatts, pairTps) : null),
  }
}

// The word and level of a threshold crossing, or null. Colour follows only
// these; the word always comes with it.
export function vramLevel(percent) {
  return percent !== null && percent !== undefined && percent > VRAM_HIGH_PERCENT ? 'error' : null
}
export function tempLevel(tempC) {
  return tempC !== null && tempC !== undefined && tempC > TEMP_HIGH_C ? 'error' : null
}

// The text of a number for a tile: a dash for null. Rates keep one decimal
// below 100.
export function formatRate(value) {
  if (value === null || value === undefined) return NO_VALUE
  return value >= 100 ? String(Math.round(value)) : String(Math.round(value * 10) / 10)
}
export function formatWholeOrDash(value) {
  return value === null || value === undefined ? NO_VALUE : String(Math.round(value))
}

export function formatCount(value) {
  return value === null || value === undefined ? NO_VALUE : new Intl.NumberFormat().format(Math.round(value))
}
export function formatDecimal(value, digits = 1) {
  return value === null || value === undefined ? NO_VALUE : String(Math.round(value * 10 ** digits) / 10 ** digits)
}
