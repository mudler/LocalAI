// Stored history for the window picker, the History tab and the History view,
// for specs and screenshots. All numbers are test data. Plain data, no
// Playwright import.

import { historyAnswer } from './telemetry-fixtures.js'

const STEPS = { '1h': 30, '6h': 300, '24h': 900, '7d': 3600 }
const SECONDS = { '1h': 3600, '6h': 21_600, '24h': 86_400, '7d': 604_800 }

export const SUMMARY = {
  observed_seconds: 82_800, tokens: 1_840_000, average_tokens_per_second: 44.1, p5_tokens_per_second: 21.3, requests: 5210,
  ttft_p50_ms: 310, ttft_p95_ms: 1250,
  gpu_utilization_percent: { average: 41, peak: 100 }, vram_used_percent: { average: 63, peak: 91 },
  ram_used_percent: { average: 30, peak: 44 }, power_watts: { average: 180, peak: 412 }, energy_wh: 4305,
}

// The answer of a history route for a window. Longer windows have a hole in the
// middle: a time in which the machine was not seen.
export function windowAnswer(window = '1h', { stored = true, base = 120, end = Date.now() } = {}) {
  const step = STEPS[window] || 30
  const count = Math.min(window === '1h' ? 40 : 168, SECONDS[window] / step)
  const points = historyAnswer(base, { count, end }).points.map((point, i) => ({ ...point, ts: new Date(end - (count - 1 - i) * step * 1000).toISOString() }))
  const hole = window === '1h' ? points : points.filter((_, i) => i < count * 0.4 || i > count * 0.55)
  return { interval_seconds: step, window_seconds: SECONDS[window], stored, points: hole, summary: window === '1h' ? { ...SUMMARY, tokens: 91_200, energy_wh: 182 } : SUMMARY }
}

const iso = date => date.toISOString().slice(0, 10)

// The answer of a daily route: two days without data, an idle day and today,
// which is only a part of a day.
export function dailyAnswer(days = 30, { stored = true, today = new Date() } = {}) {
  if (!stored) return { stored: false, days: [], last_7_days: { days_with_data: 0, summary: null }, previous_7_days: { days_with_data: 0, summary: null } }
  const list = Array.from({ length: days }, (_, i) => {
    const date = iso(new Date(today.getTime() - (days - 1 - i) * 86_400_000))
    const age = days - 1 - i
    if (age === 3 || age === 4 || (days > 20 && age > days - 6)) return { date, partial: false, summary: null }
    if (age === 2) return { date, partial: false, summary: { observed_seconds: 86_400, tokens: 0, requests: 0, power_watts: { average: 40, peak: 45 }, energy_wh: 960 } }
    const wave = 1 + Math.sin(i / 2.3) * 0.35
    return {
      date,
      partial: age === 0,
      summary: {
        ...SUMMARY, tokens: Math.round((age === 0 ? 600_000 : 1_600_000) * wave), average_tokens_per_second: Math.round(44 * wave * 10) / 10,
        ttft_p50_ms: Math.round(300 * (2 - wave)), energy_wh: Math.round((age === 0 ? 1500 : 4000) * wave),
      },
    }
  })
  return {
    stored: true,
    days: list,
    last_7_days: { days_with_data: 5, summary: { ...SUMMARY, tokens: 6_900_000, average_tokens_per_second: 46.2 } },
    previous_7_days: { days_with_data: 7, summary: { ...SUMMARY, tokens: 6_000_000, average_tokens_per_second: 48.6 } },
  }
}

export function clusterDailyAnswer(days = 30, options) {
  const daily = dailyAnswer(days, options)
  return {
    ...daily,
    days: daily.days.map(day => (day.summary ? { ...day, workers: 2 } : day)),
    workers: daily.stored ? [
      { id: 'n-gpu1', name: 'gpu-box-1', days_with_data: days - 2, summary: SUMMARY },
      { id: 'n-edge', name: 'edge-cpu', days_with_data: 4, summary: { observed_seconds: 40_000, tokens: 92_000, average_tokens_per_second: 17.8, requests: 120, ttft_p50_ms: 900 } },
      { id: 'n-old', name: 'gpu-box-0', removed: true, days_with_data: 1, summary: { observed_seconds: 3000, tokens: 1200, average_tokens_per_second: 30, requests: 3 } },
      { id: 'n-gpu3', name: 'gpu-box-3', days_with_data: 0, summary: null },
    ] : [],
  }
}

// Routes of the history, on top of mockSwarm or mockOperate (register after
// them). `log` receives every path with its query.
export async function mockHistory(page, { stored = true, log = [] } = {}) {
  await page.route(/\/api\/(nodes(\/[^/]+)?|resources)\/history(\/daily)?(\?.*)?$/, route => {
    const url = new URL(route.request().url())
    const path = url.pathname
    log.push(path + url.search)
    const days = Number(url.searchParams.get('days') || 30)
    if (path === '/api/nodes/history') return route.fallback()
    if (path === '/api/nodes/history/daily') return route.fulfill({ json: clusterDailyAnswer(days, { stored }) })
    if (path.endsWith('/daily')) return route.fulfill({ json: dailyAnswer(days, { stored }) })
    const window = url.searchParams.get('window') || '1h'
    return route.fulfill({ json: windowAnswer(stored ? window : '1h', { stored }) })
  })
}
