// The one place that knows the shape of the optional telemetry a worker (or
// the single-mode server) reports. Every reader returns null for a value that
// is absent, never zero and never an estimate; the pages show an en dash for
// null. When the backend shape changes, change this file only.
//
// Sources:
//   a worker   GET /api/nodes (and /api/nodes/{id}) carries node.telemetry
//   a worker   GET /api/nodes/{id}/history?window=1h
//   a worker   GET /api/nodes/{id}/models and /api/nodes/models carry tokens_per_second per entry
//   fleet      GET /api/nodes/summary (admin): the totals, see readSummary
//   this host  GET /api/resources carries telemetry (single mode)
//   this host  GET /system loaded_models[].tokens_per_second
//   this host  the local history path below (same point shape)
// Every field but sampled_at is omitted when unknown, and the whole object when
// nothing is known. Readings and history are the frontends' memory.

export const NODE_HISTORY_WINDOW = '1h'
export const LOCAL_HISTORY_PATH = `/api/resources/history?window=${NODE_HISTORY_WINDOW}`
export const nodeHistoryPath = id => `/api/nodes/${encodeURIComponent(id)}/history?window=${NODE_HISTORY_WINDOW}`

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

const EMPTY = Object.freeze({
  tps: null, promptTps: null, ttftP50: null, ttftP95: null, gpuPercent: null, watts: null, tempC: null, sampledAt: null,
})

// The telemetry of one source (a node, or the /system answer), every field null
// when absent. A down node, or a sample older than TELEMETRY_STALE_MS, reads as
// absent: an old number must not pass for a live one.
export function readTelemetry(source, { down = false, now = Date.now() } = {}) {
  const raw = source && typeof source === 'object' ? source.telemetry : null
  if (down || !raw || typeof raw !== 'object') return EMPTY
  const sampled = raw.sampled_at ? Date.parse(raw.sampled_at) : NaN
  if (Number.isFinite(sampled) && now - sampled > TELEMETRY_STALE_MS) return EMPTY
  return {
    tps: numberOrNull(raw.tokens_per_second),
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

// The tokens per second of one loaded model entry.
export function readModelTps(entry) {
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

// The history answer as points with short names; null when the answer is not
// the expected shape. A point keeps null for every value the worker did not
// report in that interval.
export function readHistory(answer) {
  if (!answer || typeof answer !== 'object' || !Array.isArray(answer.points)) return null
  const points = answer.points
    .map(point => ({
      ts: readTime(point?.ts),
      tps: numberOrNull(point?.tokens_per_second),
      watts: numberOrNull(point?.power_watts),
      gpu: numberOrNull(point?.gpu_utilization_percent),
      vram: numberOrNull(point?.vram_used_percent),
    }))
    .filter(point => Number.isFinite(point.ts))
    .sort((a, b) => a.ts - b.ts)
  return { intervalSeconds: numberOrNull(answer.interval_seconds), points }
}

const HISTORY_WINDOW_MS = 3_600_000

// The values of some histories on the time slots of the last hour, oldest
// first: one entry for each interval, so that a gap in time stays a gap in the
// graph. The values of a slot add up; a slot that nothing reports is null. The
// hour ends now, or at the newest point when this clock is behind the server's.
// With no point at all the answer is empty.
function slotValues(histories, key, now) {
  const slots = new Map()
  let span = 30_000
  for (const history of histories) {
    if (!history) continue
    span = (history.intervalSeconds || 30) * 1000
    for (const point of history.points) {
      // Points of different frontends or workers join the slot of their interval.
      const slot = Math.round(point.ts / span)
      const sum = slots.get(slot) ?? null
      slots.set(slot, point[key] === null ? sum : (sum ?? 0) + point[key])
    }
  }
  if (slots.size === 0) return []
  const last = Math.max(Math.floor(now / span), ...slots.keys())
  const count = Math.ceil(HISTORY_WINDOW_MS / span)
  return Array.from({ length: count }, (_, i) => slots.get(last - count + 1 + i) ?? null)
}

// One series of a history, e.g. series(history, 'tps'): numbers and nulls.
export function series(history, key, now = Date.now()) {
  return slotValues([history], key, now)
}

export function hasSeries(values) {
  return values.filter(value => value !== null).length >= 2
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
// backend sends them, win over the client sums. A total is null when no worker
// reports the value.
export function fleetTelemetry(rows, aggregates = null, { isDown = () => false, now = Date.now() } = {}) {
  const workers = rows.filter(row => row.node_type !== 'agent')
  let tps = null
  let watts = null
  let tpsReporting = 0
  let wattsReporting = 0
  // Watts per token are only meaningful over the workers that report both.
  let pairTps = 0
  let pairWatts = 0
  let pairs = 0
  for (const row of workers) {
    const reading = readTelemetry(row, { down: isDown(row), now })
    if (reading.tps !== null) { tps = (tps ?? 0) + reading.tps; tpsReporting += 1 }
    if (reading.watts !== null) { watts = (watts ?? 0) + reading.watts; wattsReporting += 1 }
    if (reading.tps !== null && reading.watts !== null) { pairTps += reading.tps; pairWatts += reading.watts; pairs += 1 }
  }
  const total = aggregates?.nodes ?? workers.length
  return {
    tps: aggregates?.tps ?? tps,
    watts: aggregates?.watts ?? watts,
    tpsReporting,
    wattsReporting: aggregates?.powerReporting ?? wattsReporting,
    total,
    // From the aggregates when the backend sends them, else from the workers that report both.
    wattsPerTps: aggregates?.watts != null && aggregates?.tps != null ? wattsPerTps(aggregates.watts, aggregates.tps) : (pairs > 0 ? wattsPerTps(pairWatts, pairTps) : null),
  }
}

// Sum several workers' histories into one series on the same time slots. A slot
// that no worker reported stays null.
export function sumHistories(histories, key, now = Date.now()) {
  return slotValues(histories, key, now)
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

// Which readings at least one worker of `rows` reports. A tile is hidden only
// when no worker reports its value; otherwise a worker that lacks it shows a dash.
export function fleetReports(rows, { isDown = () => false, now = Date.now() } = {}) {
  const out = { tps: false, power: false, gpu: false, gpuPercent: false }
  for (const row of rows) {
    if (row.node_type === 'agent') continue
    const reading = readTelemetry(row, { down: isDown(row), now })
    out.tps ||= reading.tps !== null || reading.promptTps !== null || reading.ttftP50 !== null
    out.power ||= reading.watts !== null
    out.gpu ||= reading.gpuPercent !== null || reading.tempC !== null
    out.gpuPercent ||= reading.gpuPercent !== null
  }
  return out
}

export function formatCount(value) {
  return value === null || value === undefined ? NO_VALUE : new Intl.NumberFormat().format(Math.round(value))
}
export function formatDecimal(value, digits = 1) {
  return value === null || value === undefined ? NO_VALUE : String(Math.round(value * 10 ** digits) / 10 ** digits)
}
