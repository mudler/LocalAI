// SPDX-License-Identifier: MIT
import test from 'node:test'
import assert from 'node:assert/strict'
import {
  TPS_FLOOR, liveMinute, readLive, energyPerKTokens, fleetTelemetry, formatRate, hasTelemetry, readBatch, readHistory, readModelTps, readModelTtft, readNodeList, readSummary,
  readTelemetry, tempLevel, vramLevel, wattsPerTps,
} from '../../src/utils/nodeTelemetry.js'
import { ageOf, barSlots, chartRuns, niceMax, pointAt, readingOf, summarizeHistory } from '../../src/utils/readings.js'

const NOW = Date.parse('2026-12-09T10:00:00Z')
const fresh = '2026-12-09T09:59:30Z'

test('telemetry: an absent object reads as null in every field, never zero', () => {
  for (const source of [undefined, null, {}, { telemetry: null }, { telemetry: 'x' }]) {
    const reading = readTelemetry(source, { now: NOW })
    assert.equal(hasTelemetry(reading), false)
    assert.equal(reading.tps, null)
    assert.equal(reading.watts, null)
  }
})

test('telemetry: the per-request rate reads next to the total, null when absent', () => {
  const both = readTelemetry({ telemetry: { tokens_per_second: 60, request_tokens_per_second: 20, sampled_at: fresh } }, { now: NOW })
  assert.equal(both.tps, 60)
  assert.equal(both.requestTps, 20)
  const total = readTelemetry({ telemetry: { tokens_per_second: 60, sampled_at: fresh } }, { now: NOW })
  assert.equal(total.requestTps, null)
})

test('telemetry: partial telemetry keeps what is there and nulls the rest', () => {
  const reading = readTelemetry({ telemetry: { tokens_per_second: 42.5, gpu_utilization_percent: 0, sampled_at: fresh } }, { now: NOW })
  assert.equal(reading.tps, 42.5)
  assert.equal(reading.gpuPercent, 0)
  assert.equal(reading.watts, null)
  assert.equal(reading.tempC, null)
  assert.equal(hasTelemetry(reading), true)
})

test('telemetry: junk values (strings, NaN, negatives) are absent', () => {
  const reading = readTelemetry({ telemetry: { tokens_per_second: '12', power_watts: -4, gpu_temperature_c: NaN, ttft_p50_ms: 310 } }, { now: NOW })
  assert.deepEqual([reading.tps, reading.watts, reading.tempC, reading.ttftP50], [null, null, null, 310])
})

test('telemetry: a down worker and an old sample are not live readings', () => {
  const node = { telemetry: { tokens_per_second: 10, sampled_at: '2026-12-09T09:50:00Z' } }
  assert.equal(readTelemetry(node, { now: NOW }).tps, null)
  assert.equal(readTelemetry({ telemetry: { tokens_per_second: 10, sampled_at: fresh } }, { now: NOW, down: true }).tps, null)
  assert.equal(readTelemetry({ telemetry: { tokens_per_second: 10, sampled_at: fresh } }, { now: NOW }).tps, 10)
})

test('telemetry: the same reader takes a worker or the single-mode system answer', () => {
  const system = { backends: [], telemetry: { power_watts: 90, tokens_per_second: 30 } }
  assert.equal(readTelemetry(system, { now: NOW }).watts, 90)
  assert.equal(readModelTps({ id: 'm', tokens_per_second: 12.5 }), 12.5)
  assert.equal(readModelTps({ id: 'm' }), null)
})

test('energy: watts over rate, derived only when both exist and the rate is above the floor', () => {
  assert.ok(Math.abs(energyPerKTokens(338, 142) - 0.661) < 0.001)
  assert.equal(energyPerKTokens(null, 142), null)
  assert.equal(energyPerKTokens(338, null), null)
  assert.equal(energyPerKTokens(338, TPS_FLOOR / 2), null)
  assert.equal(wattsPerTps(338, 0), null)
  assert.ok(Math.abs(wattsPerTps(338, 142) - 2.38) < 0.01)
})

const at = time => `2026-12-09T${time}Z`
const ms = time => Date.parse(at(time))
const points = list => readHistory({ interval_seconds: 30, points: list.map(([time, tps, extra]) => ({ ts: at(time), tokens_per_second: tps, ...extra })) })

test('history: points keep null for what was not reported and sort by time', () => {
  const history = readHistory({ interval_seconds: 30, points: [
    { ts: '2026-12-09T09:00:30Z', tokens_per_second: 5, power_watts: null },
    { ts: '2026-12-09T09:00:00Z', tokens_per_second: null, untimed: true, power_watts: 100, vram_used_percent: 40, ram_used_percent: 10 },
    { ts: 'broken' },
  ] })
  assert.equal(history.intervalSeconds, 30)
  assert.deepEqual(history.points.map(p => [p.tps, p.watts, p.untimed]), [[null, 100, true], [5, null, false]])
  assert.equal(history.points[0].ram, 10)
  assert.equal(readHistory(null), null)
  assert.equal(readHistory({ points: 3 }), null)
})

test('batch: one series per worker with the latest values, and their sum', () => {
  const batch = readBatch({
    interval_seconds: 90,
    nodes: { a: { points: [{ ts: at('09:00:00'), tokens_per_second: 0 }], last: { tokens_per_second: { ts: at('08:40:00'), value: 41 }, power_watts: { ts: 'x', value: 5 } } } },
    total: { points: [], last: {} },
  })
  assert.deepEqual(batch.byNode.get('a').last.tps, { value: 41, ts: ms('08:40:00') })
  assert.equal(batch.byNode.get('a').last.watts, null)
  assert.equal(batch.total.points.length, 0)
  assert.equal(readBatch(null), null)
  assert.equal(readModelTtft({ ttft_p50_ms: 250 }), 250)
  assert.equal(readModelTtft({}), null)
})

test('reading: live, idle with the last rate, quiet, untimed, offline and not read', () => {
  const read = (history, extra = {}) => readingOf({ key: 'tps', summary: history === undefined ? undefined : summarizeHistory(history), ...extra })
  const worked = points([['08:50:00', 12], ['09:00:00', 0]])
  assert.deepEqual(read(worked, { live: 30 }), { state: 'live', value: 30, ts: null })
  // A zero of now is not a measurement: the last rate and its age stay.
  assert.deepEqual(read(worked, { live: 0 }), { state: 'idle', value: 12, ts: ms('08:50:00') })
  assert.deepEqual(read(points([['09:00:00', 0]])), { state: 'quiet', value: 0, ts: null })
  // Work that gave no timing is not an idle hour.
  assert.equal(read(points([['08:59:30', null, { untimed: true }], ['09:00:00', 0]])).state, 'unreported')
  assert.equal(read(points([])).state, 'unreported')
  assert.equal(read(null).state, 'unreported')
  assert.equal(read(undefined).state, 'loading')
  assert.deepEqual(read(worked, { down: true, live: 30 }), { state: 'offline', value: 12, ts: ms('08:50:00') })
  // A gauge that stopped reporting is stale, a zero of a gauge is a reading.
  assert.equal(readingOf({ key: 'watts', live: 0, summary: undefined }).state, 'live')
  assert.equal(readingOf({ key: 'gpu', summary: summarizeHistory(points([['09:00:00', 0, { gpu_utilization_percent: 7 }]])) }).state, 'stale')
})

test('reading: ages, scales and the place of a bar or a run in time', () => {
  assert.deepEqual(ageOf(ms('08:59:30'), ms('09:00:00')), { key: 'underMinute' })
  assert.deepEqual(ageOf(ms('08:57:00'), ms('09:00:00')), { key: 'minutes', n: 3 })
  assert.deepEqual(ageOf(ms('07:00:00'), ms('09:00:00')), { key: 'hours', n: 2 })
  assert.deepEqual([niceMax(0), niceMax(11), niceMax(230), niceMax(410, 100)], [10, 20, 250, 500])

  const history = points([['08:01:30', 3], ['08:50:00', 5], ['08:50:30', 9], ['09:00:00', 0]])
  const slots = barSlots(history, 'tps', ms('09:00:00'))
  assert.equal(slots.length, 40)
  assert.deepEqual([slots[0], slots[1], slots[39], slots[33]], [3, null, 0, 9])
  // A browser clock behind the server keeps the newest point in the last slot.
  assert.equal(barSlots(history, 'tps', ms('08:55:00')).at(-1), 0)

  const runs = chartRuns(history.points, 'tps', ms('09:00:00'))
  assert.deepEqual(runs.map(run => run.map(p => p.tps)), [[3], [5, 9], [0]])
  assert.equal(pointAt(history.points, ms('08:49:45')).tps, 5)
  assert.equal(pointAt(history.points, ms('08:30:00')), null)
})

test('history: a time is an RFC 3339 string, epoch seconds or epoch milliseconds', () => {
  const read = ts => readHistory({ points: [{ ts, tokens_per_second: 1 }] }).points.length
  assert.equal(read('2026-12-09T09:00:00Z'), 1)
  assert.equal(read(1_700_000_000), 1)
  assert.equal(read(1_700_000_000_000), 1)
  assert.equal(read(null), 0)
  assert.equal(readHistory({ points: [{ ts: 1_700_000_000, tokens_per_second: 1 }] }).points[0].ts, 1_700_000_000_000)
})

test('node list: a bare array, anything else is no nodes', () => {
  assert.deepEqual(readNodeList([{ id: 'a' }]), [{ id: 'a' }])
  assert.deepEqual(readNodeList({ nodes: [] }), [])
  assert.deepEqual(readNodeList(null), [])
})

test('summary: the two totals are optional and the node count stays', () => {
  assert.deepEqual(readSummary({ total_tokens_per_second: 20, total_power_watts: 100, power_reporting_nodes: 1, nodes: 2 }), { tps: 20, watts: 100, powerReporting: 1, nodes: 2 })
  assert.deepEqual(readSummary({ power_reporting_nodes: 0, nodes: 3 }), { tps: null, watts: null, powerReporting: 0, nodes: 3 })
  assert.equal(readSummary(null), null)
  assert.equal(readSummary({}), null)
})

test('fleet: totals sum the workers that report; none reporting is null, not zero', () => {
  const rows = [
    { id: 'a', telemetry: { tokens_per_second: 100, power_watts: 200, sampled_at: fresh } },
    { id: 'b', telemetry: { tokens_per_second: 20, sampled_at: fresh } },
    { id: 'c' },
    { id: 'agent', node_type: 'agent' },
  ]
  const total = fleetTelemetry(rows, null, { now: NOW })
  assert.deepEqual([total.tps, total.watts, total.wattsReporting, total.total], [120, 200, 1, 3])
  // Only the worker that reports both counts: 200 W over 100 tok/s.
  assert.ok(Math.abs(total.wattsPerTps - 2) < 1e-9)
  const none = fleetTelemetry([{ id: 'c' }], null, { now: NOW })
  assert.deepEqual([none.tps, none.watts, none.wattsPerTps], [null, null, null])
})

test('fleet: no worker reports both watts and rate, so there is no watts per token', () => {
  const total = fleetTelemetry([{ id: 'a', telemetry: { tokens_per_second: 10, sampled_at: fresh } }, { id: 'b', telemetry: { power_watts: 90, sampled_at: fresh } }], null, { now: NOW })
  assert.deepEqual([total.tps, total.watts, total.wattsPerTps], [10, 90, null])
})

test('fleet: aggregates from the backend win over the client sums', () => {
  const total = fleetTelemetry([{ id: 'a', telemetry: { tokens_per_second: 1, sampled_at: fresh } }], { tps: 50, watts: 300, powerReporting: 2, nodes: 4 }, { now: NOW })
  assert.deepEqual([total.tps, total.watts, total.wattsReporting, total.total], [50, 300, 2, 4])
})

test('threshold words: VRAM above 90 percent and temperature above 83 C only', () => {
  assert.equal(vramLevel(90), null)
  assert.equal(vramLevel(91), 'error')
  assert.equal(vramLevel(null), null)
  assert.equal(tempLevel(83), null)
  assert.equal(tempLevel(84), 'error')
  assert.equal(tempLevel(null), null)
  assert.equal(formatRate(null), '–')
  assert.equal(formatRate(142.4), '142')
  assert.equal(formatRate(18.26), '18.3')
})

test('a machine that stopped reporting has no reading younger than its last report', () => {
  const now = Date.parse('2026-01-01T09:00:00Z')
  const lastSeen = now - 4 * 60_000 - 20_000
  const at = offset => ({ value: 5, ts: lastSeen + offset })
  // The point that holds the last heartbeat ends after it.
  const summary = { last: { gpu: at(20_000), tps: at(-600_000) }, seen: {}, untimed: false }
  for (const down of [true, false]) {
    assert.equal(readingOf({ key: 'gpu', summary, down, lastSeen, now }).ts, lastSeen)
  }
  // A rate measured before that keeps its own, older, time.
  assert.equal(readingOf({ key: 'tps', summary, down: true, lastSeen, now }).ts, lastSeen - 600_000)
  // A machine that reports on time is left alone.
  assert.equal(readingOf({ key: 'gpu', summary: { last: { gpu: { value: 5, ts: now } }, seen: {} }, lastSeen: now - 5_000, now }).ts, now)
  assert.deepEqual(ageOf(lastSeen, now), { key: 'minutes', n: 4 })
  assert.deepEqual(ageOf(now - 4 * 60_000 - 50_000, now), { key: 'minutes', n: 4 })
})

const live = (delta = 0, fields = {}) => ({
  as_of: new Date(NOW + delta).toISOString(), window_seconds: 10, output_tps: 80, per_stream_tps: 20,
  generating: 4, in_flight: 5, coverage: 'complete', ...fields,
})

test('live output: a fresh zero is distinct from a stale or missing rate', () => {
  const reading = readTelemetry({ telemetry: { live: live(), tokens_per_second: 123 } }, { now: NOW })
  assert.equal(reading.live.output, 80)
  assert.equal(reading.live.perStream, 20)
  assert.equal(reading.live.generating, 4)
  assert.equal(reading.live.inFlight, 5)
  assert.equal(reading.tps, 123)
  assert.equal(readModelTps({ live: live(), tokens_per_second: 123 }, NOW), 80)
  assert.equal(readModelTps({ live: live(-10_000), tokens_per_second: 123 }, NOW), null)
  assert.equal(readLive(live(-9999, { output_tps: 0 }), NOW).output, 0)
  assert.equal(readLive(live(-10_000), NOW).generating, null)
  assert.equal(readLive(live(0, { as_of: 'broken' }), NOW).output, null)
  assert.equal(readTelemetry({ telemetry: { live: live() } }, { down: true, now: NOW }).live.output, null)
})

test('live output: incomplete rates never hide an independently observed count', () => {
  for (const coverage of ['warming', 'partial', 'unavailable']) {
    const sample = readLive(live(0, { coverage }), NOW)
    assert.deepEqual([sample.output, sample.perStream, sample.generating], [null, null, 4])
  }
  assert.equal(readLive(live(0, { generating: null }), NOW).generating, null)
})

test('fleet: sum each reporting worker once and ignore legacy totals when live readings exist', () => {
  const a = { id: 'a', telemetry: { live: live() } }
  const b = { id: 'b', telemetry: { tokens_per_second: 13 } }
  const c = { id: 'c', telemetry: { live: live(-10_000) } }
  const d = { id: 'd', telemetry: { live: live(0, { output_tps: 0 }) } }
  const sum = fleetTelemetry([a, a, b, c, d], { tps: 45, nodes: 1 }, { now: NOW })
  assert.deepEqual([sum.tps, sum.tpsReporting, sum.liveTotal], [80, 2, 4])
  assert.equal(fleetTelemetry([b, c], { tps: 45 }, { now: NOW }).tps, null)
})

test('live history: keep every second in the minute, with gaps and no stale cutoff for earlier points', () => {
  const history = readHistory({ points: null, live: [live(-59_000), live(-1000, { coverage: 'partial' }), live()] })
  const slots = liveMinute(history.live, NOW)
  assert.equal(slots.length, 60)
  assert.deepEqual(slots.map(p => p.output).slice(0, 2), [80, null])
  assert.equal(slots.at(-2).perStream, null)
  assert.equal(slots.at(-2).generating, 4)
  assert.equal(slots.at(-1).perStream, 20)
})

test('fleet: only complete reports for the latest fresh second share a total', () => {
  const worker = (id, sample) => ({ id, telemetry: { live: sample } })
  const a = worker('a', live())
  const b = worker('b', live(-1000))
  const c = worker('c', live(0, { coverage: 'partial' }))
  const sum = fleetTelemetry([b, a], null, { now: NOW })
  assert.deepEqual([sum.tps, sum.tpsReporting, sum.liveTotal], [80, 1, 2])
  assert.equal(fleetTelemetry([b, c], null, { now: NOW }).tps, null)
  assert.equal(fleetTelemetry([b, a], null, { now: NOW, isDown: row => row.id === 'a' }).tps, 80)
})

test('fleet: a total of zero is not shown while an unmeasured worker has requests', () => {
  const worker = (id, fields) => ({ id, telemetry: { live: live(0, fields) } })
  const idle = worker('idle', { output_tps: 0, per_stream_tps: null, generating: 0, in_flight: 0 })
  const unmeasured = fields => worker('busy', { coverage: 'unavailable', output_tps: null, per_stream_tps: null, generating: null, in_flight: null, ...fields })
  for (const fields of [{ generating: 1, in_flight: 1 }, { in_flight: 1 }]) {
    const sum = fleetTelemetry([idle, unmeasured(fields)], null, { now: NOW })
    assert.deepEqual([sum.tps, sum.tpsReporting, sum.liveTotal], [null, 1, 2])
  }
  // A missing worker with nothing to do leaves the measured zero in place.
  assert.equal(fleetTelemetry([idle, unmeasured({ generating: 0, in_flight: 0 })], null, { now: NOW }).tps, 0)
  // Measured output stays as the partial total.
  const busy = worker('measured', {})
  assert.equal(fleetTelemetry([busy, unmeasured({ generating: 1, in_flight: 1 })], null, { now: NOW }).tps, 80)
})
