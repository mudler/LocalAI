// The history of a machine beyond the live readings: the windows of the charts,
// their summaries and the days of the stored history. A figure that is absent
// is null, never zero. No React here, so the unit tests read it.

// The same mark as NO_VALUE of nodeTelemetry.js, which imports this file.
const DASH = '–'
const HOUR = 3_600_000

export const WINDOWS = [
  { id: '1h', ms: HOUR },
  { id: '6h', ms: 6 * HOUR },
  { id: '24h', ms: 24 * HOUR },
  { id: '7d', ms: 7 * 24 * HOUR },
]
export const DAY_RANGES = [7, 30, 90]

export const windowOf = id => WINDOWS.find(w => w.id === id) || WINDOWS[0]

// The label in the middle of the time axis: minutes of the hour, hours of the
// hours, days of the week.
export const axisMiddle = ({ id }) => ({ '1h': '30', '6h': '3', '24h': '12', '7d': '3.5' }[id])

const number = value => (typeof value === 'number' && Number.isFinite(value) ? value : null)
const figures = raw => (raw ? { average: number(raw.average), peak: number(raw.peak) } : null)

export function readSummary(raw) {
  if (!raw || typeof raw !== 'object') return null
  return {
    observed: number(raw.observed_seconds) ?? 0,
    tokens: number(raw.tokens),
    speed: number(raw.average_tokens_per_second),
    p5: number(raw.p5_tokens_per_second),
    requests: number(raw.requests) ?? 0,
    ttft50: number(raw.ttft_p50_ms),
    ttft95: number(raw.ttft_p95_ms),
    gpu: figures(raw.gpu_utilization_percent),
    vram: figures(raw.vram_used_percent),
    ram: figures(raw.ram_used_percent),
    watts: figures(raw.power_watts),
    energy: number(raw.energy_wh),
  }
}

const readPeriod = raw => ({ daysWithData: number(raw?.days_with_data) ?? 0, summary: readSummary(raw?.summary) })

// The answer of a daily history route, or null when it is not one.
export function readDaily(answer) {
  if (!answer || typeof answer !== 'object' || !Array.isArray(answer.days)) return null
  return {
    stored: answer.stored !== false,
    days: answer.days.map(day => ({
      date: String(day.date), partial: Boolean(day.partial), summary: readSummary(day.summary), workers: number(day.workers) ?? 0,
    })),
    last7: readPeriod(answer.last_7_days),
    previous7: readPeriod(answer.previous_7_days),
    workers: (answer.workers || []).map(w => ({
      id: String(w.id), name: w.name || '', removed: Boolean(w.removed), daysWithData: number(w.days_with_data) ?? 0, summary: readSummary(w.summary),
    })),
  }
}

// The days that have a value, with their place in the range.
export function dayRuns(days, valueOf) {
  const out = []
  days.forEach((day, index) => {
    const value = valueOf(day)
    if (value !== null && value !== undefined) out.push({ index, value, partial: Boolean(day.partial) })
  })
  return out
}

export function latestDay(days, valueOf) {
  const runs = dayRuns(days, valueOf)
  return runs.length ? days[runs[runs.length - 1].index] : null
}

// The change from `before` to `now` in percent, or null when it has no meaning.
export function changePercent(now, before) {
  if (number(now) === null || number(before) === null || before === 0) return null
  return Math.round(((now - before) / before) * 100)
}

export function formatTokens(value, language) {
  if (value === null || value === undefined) return DASH
  return new Intl.NumberFormat(language, { notation: 'compact', maximumFractionDigits: 1 }).format(value)
}

export function formatEnergy(wh) {
  if (wh === null || wh === undefined) return { value: DASH, unit: '' }
  if (wh >= 1000) return { value: String(Math.round(wh / 10) / 100), unit: 'kWh' }
  return { value: String(wh >= 10 ? Math.round(wh) : Math.round(wh * 10) / 10), unit: 'Wh' }
}

// A UTC day of the server, written in the language of the page.
export function formatDay(date, language) {
  return new Date(`${date}T00:00:00Z`).toLocaleDateString(language, { day: 'numeric', month: 'short', timeZone: 'UTC' })
}
