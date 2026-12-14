import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  WINDOWS, axisMiddle, changePercent, dayRuns, formatEnergy, formatTokens, latestDay, readDaily, readSummary, windowOf,
} from '../../src/utils/history.js'
import { chartRuns } from '../../src/utils/readings.js'
import { readHistory } from '../../src/utils/nodeTelemetry.js'

test('history: an unknown window reads as the last hour', () => {
  assert.equal(windowOf('24h').ms, 86_400_000)
  assert.equal(windowOf('72h').id, '1h')
  assert.equal(windowOf(null).id, '1h')
  assert.deepEqual(WINDOWS.map(w => axisMiddle(w)), ['30', '3', '12', '3.5'])
})

test('history: a summary keeps a missing figure as null, never zero', () => {
  const s = readSummary({ observed_seconds: 60, tokens: 0, requests: 0, power_watts: { average: 100, peak: 200 } })
  assert.equal(s.tokens, 0)
  assert.equal(s.speed, null)
  assert.equal(s.ttft50, null)
  assert.deepEqual(s.watts, { average: 100, peak: 200 })
  assert.equal(s.gpu, null)
  assert.equal(s.energy, null)
  assert.equal(readSummary(null), null)
})

test('history: a day without data is null and not a day of zeros', () => {
  const daily = readDaily({
    stored: true,
    days: [
      { date: '2026-01-01', partial: false, summary: null },
      { date: '2026-01-02', partial: true, summary: { observed_seconds: 30, tokens: 0, requests: 0 } },
    ],
    last_7_days: { days_with_data: 1, summary: { tokens: 0 } },
    previous_7_days: { days_with_data: 0, summary: null },
  })
  assert.equal(daily.stored, true)
  assert.equal(daily.days[0].summary, null)
  assert.equal(daily.days[1].summary.tokens, 0)
  assert.equal(daily.days[1].partial, true)
  assert.equal(daily.previous7.summary, null)
  assert.equal(latestDay(daily.days, d => d.summary?.tokens).date, '2026-01-02')
  assert.equal(latestDay(daily.days, d => d.summary?.speed), null)
  assert.deepEqual(daily.workers, [])
  assert.equal(readDaily({ error: 'x' }), null)
})

test('history: the change against the week before needs both weeks', () => {
  assert.equal(changePercent(150, 100), 50)
  assert.equal(changePercent(50, 100), -50)
  assert.equal(changePercent(10, 0), null)
  assert.equal(changePercent(10, null), null)
  assert.equal(changePercent(null, 10), null)
})

test('history: bars of days keep their place, and a gap has none', () => {
  const days = [{ summary: { tokens: 5 } }, { summary: null }, { summary: { tokens: 0 }, partial: true }]
  assert.deepEqual(dayRuns(days, d => d.summary?.tokens), [
    { index: 0, value: 5, partial: false },
    { index: 2, value: 0, partial: true },
  ])
})

test('history: tokens and energy are short', () => {
  assert.equal(formatTokens(950, 'en'), '950')
  assert.equal(formatTokens(1_840_000, 'en'), '1.8M')
  assert.equal(formatTokens(null, 'en'), '–')
  assert.deepEqual(formatEnergy(412.4), { value: '412', unit: 'Wh' })
  assert.deepEqual(formatEnergy(4305), { value: '4.31', unit: 'kWh' })
  assert.deepEqual(formatEnergy(2.34), { value: '2.3', unit: 'Wh' })
  assert.deepEqual(formatEnergy(null), { value: '–', unit: '' })
})

test('history: a chart of a longer window keeps its older points', () => {
  const now = Date.parse('2026-01-02T00:00:00Z')
  const points = [{ ts: now - 20 * 3_600_000, tps: 1 }, { ts: now - 900_000, tps: 2 }]
  assert.equal(chartRuns(points, 'tps', now, 900_000).length, 1)
  assert.equal(chartRuns(points, 'tps', now, 900_000, 86_400_000).length, 2)
})

test('history: the answer says whether history is stored', () => {
  const answer = readHistory({ interval_seconds: 300, points: [], stored: false, summary: { observed_seconds: 0, requests: 0 } })
  assert.equal(answer.stored, false)
  assert.equal(answer.summary.observed, 0)
  assert.equal('stored' in readHistory({ points: [] }), false)
})
