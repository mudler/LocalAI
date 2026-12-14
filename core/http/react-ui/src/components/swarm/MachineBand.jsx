/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import {
  NO_VALUE, energyPerKTokens, formatCount, formatDecimal, formatRate, tempLevel, vramLevel, wattsPerTps,
} from '../../utils/nodeTelemetry'
import { formatEnergy, formatTokens } from '../../utils/history'
import { isDim, niceMax, peakOf, readingOf, stateText, summarizeHistory } from '../../utils/readings'
import { formatBytes } from '../nodes/nodeStatus'
import { StatusChip } from '../ui'
import Figure from './Figure'
import { WindowCharts } from './MachineCharts'

// The band of charts and the row of figures of a machine: the page of a worker
// and the This machine page both draw them, so the two never differ. All four
// charts and every figure are always there; a reading that is missing says why
// in its place.

// What the window adds up to, under each chart. Every row is always there: a
// figure that is not known is a dash, and nothing before the answer is read.
function windowStats(summary, loading, memoryField, t, language) {
  const show = (value, format) => (loading ? '' : value === null || value === undefined ? NO_VALUE : format(value))
  const rate = v => `${formatRate(v)} tok/s`
  const percent = v => `${Math.round(v)}%`
  const watts = v => `${Math.round(v)} W`
  const seconds = v => `${formatDecimal(v / 1000, 2)} s`
  const row = (id, value) => ({ id, label: t(`stat.${id}`), value })
  const averagePeak = (figures, format) => [row('average', show(figures?.average, format)), row('peak', show(figures?.peak, format))]
  const energy = formatEnergy(summary?.energy)
  return {
    throughput: [
      row('average', show(summary?.speed, rate)),
      row('beaten', show(summary?.p5, rate)),
      row('tokens', show(summary?.tokens, v => formatTokens(v, language))),
      row('firstToken', show(summary?.ttft50, v => `${seconds(v)} · p95 ${summary.ttft95 === null ? NO_VALUE : seconds(summary.ttft95)}`)),
    ],
    gpu: averagePeak(summary?.gpu, percent),
    vram: averagePeak(summary?.[memoryField], percent),
    power: [
      row('average', show(summary?.watts?.average, watts)),
      row('energy', show(summary?.energy, () => `${energy.value} ${energy.unit}`)),
    ],
  }
}

// The second line of the throughput reading: the window, then the mean rate of
// one request when the worker reports it (the total above is shared by every
// request running at once, so it is never lower than this).
export function perRequestSub(t, requestTps) {
  const window = t('telemetry.generatedWindow')
  return requestTps === null || requestTps === undefined ? window : `${window} · ${t('telemetry.perRequest', { value: formatRate(requestTps) })}`
}

// The four charts over one window. `reading` is readTelemetry(), `memory` is
// memoryOf(), `history` is the last hour as readHistory() gives it: undefined
// until it is read. The values of now always come from it; the plots and their
// summaries come from `plotted`, the history of `window`.
export function MachineBand({ reading, memory, history, plotted = history, window = '1h', down = false, lastSeen = null, now, host = false, memoryNote }) {
  const { t, i18n } = useTranslation('cluster')
  const summary = history === undefined ? undefined : summarizeHistory(history)
  const memoryField = memory?.kind === 'gpu' ? 'vram' : 'ram'
  const of = (key, live) => readingOf({ key, live, summary, down, lastSeen, now })
  const rate = of('tps', reading.tps)
  const gpu = of('gpu', reading.gpuPercent)
  const watts = of('watts', reading.watts)
  const used = of(memoryField, memory ? memory.usagePercent : null)
  const hot = gpu.state === 'live' ? tempLevel(reading.tempC) : null
  const full = memory?.kind === 'gpu' && used.state === 'live' ? vramLevel(memory.usagePercent) : null

  // The value, unit and second line of a reading. A dash is only for "not reported".
  const shown = (r, format, unit, live) => ({
    value: r.value === null ? (r.state === 'loading' ? '' : r.state === 'offline' ? '' : NO_VALUE) : format(r.value),
    unit: r.value === null ? '' : unit,
    sub: r.state === 'idle' ? t('reading.idle', { age: stateText(r, t, { now }) }) : stateText(r, t, { live, now }),
    dim: isDim(r),
    state: r.state,
  })
  const percent = value => String(Math.round(value))
  const peak = key => peakOf([plotted], key)
  const stats = windowStats(plotted?.summary, plotted === undefined, memoryField, t, i18n.language)
  const alt = (name, key, format) => {
    const values = (plotted?.points || []).map(p => p[key]).filter(v => v !== null && v !== undefined)
    const hour = window === '1h'
    const span = hour ? undefined : t(`window.${window}`)
    return values.length === 0
      ? t(hour ? 'chart.altEmpty' : 'chart.altEmptyIn', { name, window: span })
      : t(hour ? 'chart.alt' : 'chart.altIn', { name, window: span, min: format(Math.min(...values)), max: format(Math.max(...values)) })
  }
  const memoryName = memory && memory.kind !== 'gpu' ? t('chart.ram') : t('chart.vram')
  const bytes = memory ? `${formatBytes(memory.used)} / ${formatBytes(memory.total)}` : ''

  const charts = [
    {
      id: 'throughput', title: t('telemetry.throughput'), field: 'tps', kind: 'bars', max: niceMax(peak('tps')),
      ...shown(rate, formatRate, 'tok/s', perRequestSub(t, reading.requestTps)),
      format: formatRate, alt: alt(t('telemetry.throughput'), 'tps', formatRate), stats: stats.throughput,
    },
    {
      id: 'gpu', title: 'GPU', field: 'gpu', kind: 'area', max: 100,
      ...shown(gpu, percent, '%', reading.tempC === null ? null : `${Math.round(reading.tempC)} °C`),
      level: hot ? 'error' : null,
      flag: hot ? <StatusChip tone="error">{t('telemetry.hot')}</StatusChip> : null,
      format: percent, alt: alt('GPU', 'gpu', percent), stats: stats.gpu,
    },
    {
      id: 'vram', title: memoryName, field: memoryField, kind: 'area', max: 100,
      ...shown(used, percent, '%', [bytes, memoryNote].filter(Boolean).join(' · ')),
      level: full ? 'error' : null,
      flag: full ? <StatusChip tone="error">{t('telemetry.nearlyFull')}</StatusChip> : null,
      format: percent, alt: alt(memoryName, memoryField, percent), stats: stats.vram,
    },
    {
      id: 'power', title: t('telemetry.power'), field: 'watts', kind: 'area', max: niceMax(peak('watts'), 100),
      ...shown(watts, percent, 'W', host ? t('telemetry.ownReadingHost') : t('telemetry.ownReading')),
      format: percent, alt: alt(t('telemetry.power'), 'watts', percent), stats: stats.power,
    },
  ]
  return <WindowCharts charts={charts} history={plotted} now={now} window={window} label={t('telemetry.label')} />
}

// The figures of the rates that have no chart: first token, prompt rate and
// energy. Nothing generating reads "idle"; a dash is a backend or a GPU that
// does not report.
export function rateFigures({ reading, history, down, t, now }) {
  const summary = history === undefined ? undefined : summarizeHistory(history)
  const rate = readingOf({ key: 'tps', live: reading.tps, summary, down })
  const silent = rate.state === 'unreported'
  const absent = idleSub => {
    if (down) return { value: t('reading.offline'), dim: true }
    if (rate.state === 'loading') return { value: '', sub: '' }
    if (silent) return { value: NO_VALUE, sub: t('reading.unreported') }
    return { value: t('reading.idleWord'), sub: idleSub, dim: true }
  }
  const ttft = reading.ttftP50 === null
    ? absent(t('reading.noneInFive'))
    : { value: formatDecimal(reading.ttftP50 / 1000, 2), unit: 's', sub: reading.ttftP95 === null ? t('telemetry.median') : t('telemetry.p95', { value: formatDecimal(reading.ttftP95 / 1000, 2) }) }
  const prompt = reading.promptTps === null
    ? absent(t('reading.noneNow'))
    : { value: formatCount(reading.promptTps), unit: 'tok/s', sub: t('telemetry.generatedWindow') }
  const perToken = wattsPerTps(reading.watts, reading.tps)
  const energy = perToken === null
    ? (reading.watts === null && !down ? { value: NO_VALUE, sub: t('reading.unreported') } : absent(t('reading.noneNow')))
    : { value: formatDecimal(energyPerKTokens(reading.watts, reading.tps), 2), unit: 'Wh', sub: t('telemetry.wattsPerTps', { value: formatDecimal(perToken, 1) }) }
  return [
    { id: 'ttft', label: t('figure.firstToken'), ...ttft },
    { id: 'prompt', label: t('figure.prompt'), ...prompt },
    { id: 'energy', label: t('figure.energy'), ...energy },
  ]
}

export function FigureRow({ items, label }) {
  return (
    <section className="wk-figures" aria-label={label}>
      {items.map(({ id, ...item }) => <Figure key={id} testId={`figure-${id}`} {...item} />)}
    </section>
  )
}
