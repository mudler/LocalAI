/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { axisMiddle, windowOf } from '../../utils/history'
import { barSlots, chartRuns, pointAt } from '../../utils/readings'

// The charts of the Workers pages: SVG, no chart library. Every one covers the
// same window of time (x is time, not the index of a point), has a zero baseline
// drawn only where the machine was watched, and no line across a gap. A rate
// comes in bursts, so it is drawn as bars: one short generation stays visible.

const W = 1000
const H = 100
const round = value => Math.round(value * 100) / 100

function Plot({ points, field, max, kind, now, cursor, interval, windowMs }) {
  const x = ts => round(Math.min(W, Math.max(0, ((ts - (now - windowMs)) / windowMs) * W)))
  const y = value => round(H - Math.min(1, value / max) * H)
  const runs = chartRuns(points, field, now, interval, windowMs)
  return (
    <svg className="wk-chart__svg" viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" aria-hidden="true" focusable="false">
      {runs.map(run => (
        <path key={`base${run[0].ts}`} className="wk-chart__base" d={`M${x(run[0].ts - interval)} ${H}L${x(run[run.length - 1].ts)} ${H}`} vectorEffect="non-scaling-stroke" />
      ))}
      {kind === 'bars'
        ? runs.flat().filter(point => point[field] > 0).map(point => {
          const left = x(point.ts - interval)
          const top = Math.min(H - 4, y(point[field]))
          return <rect key={point.ts} className="wk-chart__bar" x={left} y={top} width={round(Math.max(Math.min(6, (interval / windowMs) * W * 0.8), x(point.ts) - left - 1))} height={round(H - top)} />
        })
        : runs.map(run => {
          // A step area: each reading holds for its interval.
          const d = run.map((point, i) => `${i ? 'L' : 'M'}${x(point.ts - interval)} ${y(point[field])}L${x(point.ts)} ${y(point[field])}`).join('')
          return (
            <g key={run[0].ts}>
              <path className="wk-chart__area" d={`${d}L${x(run[run.length - 1].ts)} ${H}L${x(run[0].ts - interval)} ${H}Z`} />
              <path className="wk-chart__line" d={d} vectorEffect="non-scaling-stroke" />
            </g>
          )
        })}
      {cursor !== null && <path className="wk-chart__cursor" d={`M${round(cursor * W)} 0L${round(cursor * W)} ${H}`} vectorEffect="non-scaling-stroke" />}
    </svg>
  )
}

// Several charts over one window with one cursor: pointing at a time (or moving
// with the arrow keys) reads every chart at that time.
//
//   charts  [{ id, title, field, kind: 'bars' | 'area', max, value, unit,
//             sub, dim, level, state, flag, format(value), alt, stats }]
//   stats   [{ id, label, value }]: what the window adds up to, under the chart
//   window  an id of WINDOWS (utils/history.js)
export function WindowCharts({ charts, history, now, label, window = '1h' }) {
  const { t, i18n } = useTranslation('cluster')
  const [cursor, setCursor] = useState(null)
  const points = history?.points || []
  const interval = (history?.intervalSeconds || 30) * 1000
  const span = windowOf(window)
  const windowMs = span.ms
  const at = cursor === null ? null : now - windowMs + cursor * windowMs
  const time = at === null ? '' : new Date(at).toLocaleString(i18n.language, {
    // A week needs the day as well as the time.
    ...(span.id === '7d' ? { weekday: 'short' } : {}), hour: '2-digit', minute: '2-digit',
  })

  const move = event => {
    const box = event.currentTarget.getBoundingClientRect()
    setCursor(Math.min(1, Math.max(0, (event.clientX - box.left) / box.width)))
  }
  const keys = event => {
    const step = interval / windowMs
    if (event.key === 'Escape') { setCursor(null); return }
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
    event.preventDefault()
    setCursor(current => Math.min(1, Math.max(0, (current ?? 1) + (event.key === 'ArrowLeft' ? -step : step))))
  }

  return (
    <section className="wk-band" aria-label={label} data-testid="telemetry-tiles">
      {charts.map(chart => {
        const point = at === null ? null : pointAt(points, at, interval)
        const hovered = at !== null
        const read = point?.[chart.field]
        const value = hovered ? (read === null || read === undefined ? '' : chart.format(read)) : chart.value
        return (
          <div key={chart.id} className="wk-chart" data-testid={`tile-${chart.id}`} data-state={chart.state}>
            <h2 className="wk-chart__title">{chart.title}</h2>
            <p className="wk-chart__value" data-dim={(!hovered && chart.dim) || undefined} data-level={(!hovered && chart.level) || undefined}>
              <span data-testid={`tile-${chart.id}-value`}>{value || ' '}</span>
              {value && value !== '–' && chart.unit && <small>{chart.unit}</small>}
              {!hovered && chart.flag}
            </p>
            <p className="wk-chart__sub" data-testid={`tile-${chart.id}-sub`}>
              {hovered ? [time, value ? null : t('chart.noReading')].filter(Boolean).join(' · ') : chart.sub || ' '}
            </p>
            <span className="wk-chart__max">{chart.max}</span>
            <div
              className="wk-chart__plot" tabIndex={0} role="img" aria-label={chart.alt}
              onPointerMove={move} onPointerDown={move} onPointerLeave={() => setCursor(null)} onKeyDown={keys} onBlur={() => setCursor(null)}
            >
              <Plot points={points} field={chart.field} max={chart.max} kind={chart.kind} now={now} cursor={cursor} interval={interval} windowMs={windowMs} />
            </div>
            <p className="wk-chart__axis" aria-hidden="true">
              <span>{span.id === '1h' ? t('chart.hourAgo') : t(`chart.ago.${span.id}`)}</span><span>{axisMiddle(span)}</span><span>{t('age.now')}</span>
            </p>
            {chart.stats && (
              <dl className="wk-chart__stats" data-testid={`tile-${chart.id}-summary`}>
                {chart.stats.map(stat => (
                  <div key={stat.id} data-stat={stat.id}><dt>{stat.label}</dt><dd>{stat.value || ' '}</dd></div>
                ))}
              </dl>
            )}
          </div>
        )
      })}
    </section>
  )
}

// The small graph of a list row and of the summary: 40 bars for the hour, all
// rows on one scale. The box is there with or without data.
export function MiniBars({ history, field = 'tps', max, now, label }) {
  const slots = barSlots(history, field, now)
  return (
    <span className="wk-mini" role="img" aria-label={label} data-testid="mini-bars">
      <svg viewBox={`0 0 ${slots.length * 3} 28`} preserveAspectRatio="none" aria-hidden="true" focusable="false">
        {slots.map((value, i) => {
          if (value === null) return null
          const height = value > 0 ? Math.min(28, Math.max(4, (value / max) * 28)) : 1
          return <rect key={i} className={value > 0 ? 'wk-mini__bar' : 'wk-mini__zero'} x={i * 3} y={28 - height} width={value > 0 ? 2.4 : 3} height={height} />
        })}
      </svg>
    </span>
  )
}
