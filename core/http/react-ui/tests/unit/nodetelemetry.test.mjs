// SPDX-License-Identifier: MIT
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import ts from 'typescript'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import {
  TPS_FLOOR, energyPerKTokens, fleetTelemetry, formatRate, hasSeries, hasTelemetry, readHistory, readModelTps, readNodeList, readSummary,
  readTelemetry, series, sumHistories, tempLevel, vramLevel, wattsPerTps,
} from '../../src/utils/nodeTelemetry.js'
import { sparklineGeometry } from '../../src/utils/sparkline.js'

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

test('history: points keep null for what was not reported and sort by time', () => {
  const history = readHistory({ interval_seconds: 30, points: [
    { ts: '2026-12-09T09:00:30Z', tokens_per_second: 5, power_watts: null },
    { ts: '2026-12-09T09:00:00Z', tokens_per_second: null, power_watts: 100, gpu_utilization_percent: 50, vram_used_percent: 40 },
    { ts: 'broken' },
  ] })
  assert.equal(history.intervalSeconds, 30)
  const now = Date.parse('2026-12-09T09:00:30Z')
  assert.deepEqual(series(history, 'tps', now).slice(-3), [null, null, 5])
  assert.deepEqual(series(history, 'watts', now).slice(-2), [100, null])
  assert.equal(hasSeries(series(history, 'tps', now)), false)
  assert.equal(readHistory(null), null)
  assert.equal(readHistory({ points: 3 }), null)
  assert.deepEqual(series(null, 'tps'), [])
  assert.deepEqual(series(readHistory({ points: [] }), 'tps'), [])
})

const at = time => `2026-12-09T${time}Z`
const points = list => readHistory({ interval_seconds: 30, points: list.map(([time, tps]) => ({ ts: at(time), tokens_per_second: tps })) })

test('history: a series keeps one slot per interval of the last hour', () => {
  // Two bursts with ten minutes that nobody observed between them.
  const history = points([['08:40:00', 3], ['08:40:30', 0], ['08:50:30', 7]])
  const values = series(history, 'tps', Date.parse(at('09:00:00')))
  assert.equal(values.length, 120)
  // 09:00:00 is the last slot, so 08:40:00 is 40 slots before it.
  assert.deepEqual([values[79], values[80], values[81]], [3, 0, null])
  assert.equal(values[100], 7)
  assert.equal(values.filter(value => value !== null).length, 3)
  // A zero is a reading and stays one.
  assert.equal(hasSeries(series(points([['08:59:30', 0], ['09:00:00', 0]]), 'tps', Date.parse(at('09:00:00')))), true)
  // A browser clock behind the server still shows the newest point.
  assert.equal(series(history, 'tps', Date.parse(at('08:45:00'))).at(-1), 7)
  // Points older than the hour are left out.
  assert.equal(series(history, 'tps', Date.parse(at('09:50:00'))).filter(value => value !== null).length, 1)
})

test('sparkline: a point sits at its time', () => {
  const geometry = sparklineGeometry(series(points([['08:00:30', 1], ['09:00:00', 2]]), 'tps', Date.parse(at('09:00:00'))))
  assert.deepEqual(geometry.dots.map(dot => dot.x), [2, 98])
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

test('fleet history: histories are summed per time slot and gaps keep their slot', () => {
  const now = Date.parse(at('09:00:00'))
  const a = points([['08:50:00', 1], ['08:50:30', 2], ['08:59:30', 0]])
  const b = points([['08:50:30', 5], ['08:55:00', null]])
  const total = sumHistories([a, b, null], 'tps', now)
  assert.equal(total.length, 120)
  assert.deepEqual([total[99], total[100], total[101], total[109], total[118], total[119]], [1, 7, null, null, 0, null])
  // Points a few seconds apart still share a 30 s slot.
  const c = points([['08:59:30', 1], ['09:00:00', 1]])
  const d = points([['08:59:33', 2], ['09:00:03', 2]])
  assert.deepEqual(sumHistories([c, d], 'tps', now).slice(-2), [3, 3])
  assert.deepEqual(sumHistories([null], 'tps', now), [])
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

test('sparkline geometry: nothing under two numbers, gaps split the line, a lone point is a dot', () => {
  assert.equal(sparklineGeometry(undefined), null)
  assert.equal(sparklineGeometry([]), null)
  assert.equal(sparklineGeometry([5]), null)
  assert.equal(sparklineGeometry([null, 5, null]), null)
  const flat = sparklineGeometry([3, 3, 3])
  assert.equal(flat.lines.length, 1)
  assert.match(flat.lines[0], /^M2 12 L50 12 L98 12$/)
  const gap = sparklineGeometry([1, 2, null, 4, null, 6, 7])
  assert.equal(gap.lines.length, 2)
  assert.equal(gap.dots.length, 1)
  assert.equal(gap.areas.length, 2)
  const bad = sparklineGeometry([1, 'x', NaN, 2, 3])
  assert.equal(bad.lines.length, 1)
  assert.equal(bad.dots.length, 1)
  assert.ok(sparklineGeometry([1, 9]).lines[0].includes('M2 22'))
})

// Compile the production Sparkline with the model passed in.
const source = readFileSync(new URL('../../src/components/Sparkline.jsx', import.meta.url), 'utf8')
const compiled = ts.transpileModule(source.replace(/^import .*\n/gm, '').replace('export default function', 'function'), {
  compilerOptions: { jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None }, fileName: 'Sparkline.jsx',
}).outputText
const Sparkline = new Function('React', 'sparklineGeometry', `${compiled}; return Sparkline`)(React, sparklineGeometry)
const html = props => renderToStaticMarkup(React.createElement(Sparkline, props))

test('Sparkline: drawing is hidden from assistive tech, the text alternative is a span', () => {
  const out = html({ points: [1, 2, 3], label: 'Last hour, 1 to 3 tok/s' })
  assert.match(out, /<svg[^>]*aria-hidden="true"/)
  assert.match(out, /<span class="dk-sr-only">Last hour, 1 to 3 tok\/s<\/span>/)
  assert.match(out, /class="spark__line"/)
})

test('Sparkline: null points break the line and fewer than two numbers draw nothing', () => {
  assert.equal(html({ points: [1, null, 3, 4] }).match(/class="spark__line"/g).length, 1)
  assert.equal(html({ points: [1, null, 3] }).match(/class="spark__dot"/g).length, 2)
  assert.equal(html({ points: [null, null] }), '')
  assert.equal(html({ points: [4] }), '')
  assert.equal(html({}), '')
})
