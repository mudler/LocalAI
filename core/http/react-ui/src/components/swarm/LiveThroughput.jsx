// SPDX-License-Identifier: MIT
/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { NO_VALUE, formatCount, formatRate, liveMinute } from '../../utils/nodeTelemetry'
import { chartRuns, niceMax } from '../../utils/readings'

function LiveChart({ history, end }) {
  const { t, i18n } = useTranslation('cluster')
  const [cursor, setCursor] = useState(null)
  const points = liveMinute(history?.live, end)
  const max = niceMax(Math.max(...points.flatMap(p => [p.output, p.perStream])))
  const clock = ts => new Date(ts).toLocaleTimeString(i18n.language, { hour12: false })
  const x = ts => (ts - end) / 1000 + 59
  const y = value => 100 - 100 * value / max
  const series = key => chartRuns(points, key, end, 1000, 60_000).map(run => (
    <path
      key={run[0].ts} data-series={key} vectorEffect="non-scaling-stroke"
      d={run.map((p, i) => `${i ? 'L' : 'M'}${x(p.ts)} ${y(p[key])}`).join('') + (run.length === 1 ? 'h0.1' : '')}
    />
  ))
  const select = index => setCursor(points[Math.max(0, Math.min(59, index))].ts)
  const index = cursor === null ? 59 : Math.max(0, Math.min(59, Math.round(x(cursor))))
  const point = points[index]
  const move = event => {
    const box = event.currentTarget.getBoundingClientRect()
    select(Math.round(59 * (event.clientX - box.left) / box.width))
  }
  const keys = event => {
    const targets = { ArrowLeft: index - 1, ArrowDown: index - 1, ArrowRight: index + 1, ArrowUp: index + 1, Home: 0, End: 59 }
    if (event.key === 'Escape') setCursor(null)
    if (!Object.hasOwn(targets, event.key)) return
    event.preventDefault()
    select(targets[event.key])
  }
  const describe = (key, value) => `${t(key)} ${value == null ? NO_VALUE : formatRate(value) + ' tok/s'}`
  const description = [clock(point.ts), describe('live.total', point.output), describe('live.perStream', point.perStream),
    `${t('live.streams')} ${point.generating ?? NO_VALUE}`].join(' · ')
  return (
    <div className="wk-live__chart">
      <div className="wk-live__caption">
        <span>{cursor === null ? t('live.minute') : description}</span><span>{max} tok/s</span>
      </div>
      <div
        className="wk-chart__plot" role="slider" tabIndex={0} aria-label={t('live.minute')}
        aria-valuemin={0} aria-valuemax={59} aria-valuenow={index} aria-valuetext={description}
        onPointerMove={move} onPointerDown={move} onPointerLeave={() => setCursor(null)} onKeyDown={keys}
        onFocus={() => setCursor(current => current ?? end)} onBlur={() => setCursor(null)}
      >
        <svg className="wk-chart__svg" viewBox="0 0 59 100" preserveAspectRatio="none" aria-hidden="true">
          <g>{series('output')}</g>
          <g>{series('perStream')}</g>
          {cursor !== null && <path className="wk-chart__cursor" d={`M${index} 0v100`} vectorEffect="non-scaling-stroke" />}
        </svg>
      </div>
      <p className="wk-chart__axis" aria-hidden="true"><span>{clock(points[0].ts)}</span><span>{clock(end)}</span></p>
    </div>
  )
}

export default function LiveThroughput({ reading, history, now, noActiveRequests = false }) {
  const { t } = useTranslation('cluster')
  const { live } = reading
  if (!live) return null
  const range = t('live.window')
  const age = Math.max(0, Math.floor((now - live.ts) / 1000))
  const status = [
    live.output === null && t('live.unavailable'),
    noActiveRequests && live.generating === 0 && live.inFlight === 0 && t('reading.idleWord'),
    live.generating === 0 && live.inFlight > 0 && t('live.waiting'),
    Number.isFinite(age) && t('live.age', { n: age }),
  ].filter(Boolean).join(' · ')
  const metric = (key, label, value, sub, unit = 'tok/s') => (
    <div data-metric={key}>
      <dt>{t(label)}</dt>
      <dd className="wk-chart__value">{value}{value !== NO_VALUE && unit && <small>{unit}</small>}</dd>
      <dd className="wk-chart__sub">{sub}</dd>
    </div>
  )
  // Chart and headline polls are independent. Keep the last minute in place
  // between polls, then roll expired samples off even if the network is down.
  const end = live.fresh ? live.ts : Math.floor(now / 1000) * 1000
  return (
    <section className="wk-live" aria-label={t('telemetry.label')} data-testid="live-throughput">
      <div className="wk-live__head">
        <h2 className="sw-h2">{t('telemetry.label')}</h2>
        <span>{status}</span>
      </div>
      <div className="wk-live__body">
        <dl>
          {metric('output', 'live.total', formatRate(live.output), range)}
          {metric('perStream', 'live.perStream', formatRate(live.perStream), range)}
          {metric('generating', 'live.generating', formatCount(live.generating), t('live.streams'), '')}
          {metric('prefill', 'live.prefill', formatCount(live.fresh ? reading.promptTps : null), range)}
        </dl>
        <LiveChart history={history} end={end} />
      </div>
      <details>
        <summary>{t('live.help')}</summary>
        <p>{t('live.explanation')}</p>
      </details>
    </section>
  )
}
