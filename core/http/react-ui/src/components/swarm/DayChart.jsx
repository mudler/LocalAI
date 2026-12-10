import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { dayRuns, formatDay, latestDay } from '../../utils/history'
import { niceMax } from '../../utils/readings'

const SLOT = 10
const H = 100
const round = value => Math.round(value * 100) / 100

// One bar for each day. A day without data has none, a day with a zero has a
// mark on the baseline, and a part of a day is drawn lighter. Pointing at a bar
// (or moving with the arrow keys) reads that day; else the value is of the
// latest day that has one.
//
//   days     readDaily().days
//   valueOf  (day) => number | null
//   format   (value) => { value, unit }
export default function DayChart({ id, title, days, valueOf, format, floor = 10 }) {
  const { t, i18n } = useTranslation('cluster')
  const [cursor, setCursor] = useState(null)
  const runs = dayRuns(days, valueOf)
  const max = niceMax(Math.max(0, ...runs.map(run => run.value)), floor)
  const width = Math.max(1, days.length) * SLOT
  const shown = cursor === null ? latestDay(days, valueOf) : days[Math.min(cursor, days.length - 1)]
  const read = shown ? valueOf(shown) : null
  const text = read === null || read === undefined ? { value: '–', unit: '' } : format(read)
  const sub = shown
    ? [formatDay(shown.date, i18n.language), read === null || read === undefined ? t('history.noData') : null, shown.partial ? t('history.partial') : null].filter(Boolean).join(' · ')
    : t('history.noData')
  const top = format(max)

  const move = event => {
    const box = event.currentTarget.getBoundingClientRect()
    setCursor(Math.min(days.length - 1, Math.max(0, Math.floor(((event.clientX - box.left) / box.width) * days.length))))
  }
  const keys = event => {
    if (event.key === 'Escape') { setCursor(null); return }
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
    event.preventDefault()
    setCursor(current => Math.min(days.length - 1, Math.max(0, (current ?? days.length) + (event.key === 'ArrowLeft' ? -1 : 1))))
  }
  const alt = runs.length === 0
    ? t('history.altEmpty', { name: title })
    : t('history.alt', { name: title, count: runs.length, total: days.length })

  return (
    <div className="wk-chart" data-testid={`days-${id}`}>
      <h3 className="wk-chart__title">{title}</h3>
      <p className="wk-chart__value">
        <span data-testid={`days-${id}-value`}>{text.value}</span>
        {text.unit && <small>{text.unit}</small>}
      </p>
      <p className="wk-chart__sub" data-testid={`days-${id}-sub`}>{sub}</p>
      <span className="wk-chart__max">{[top.value, top.unit].filter(Boolean).join(' ')}</span>
      <div
        className="wk-chart__plot" tabIndex={0} role="img" aria-label={alt}
        onPointerMove={move} onPointerDown={move} onPointerLeave={() => setCursor(null)} onKeyDown={keys} onBlur={() => setCursor(null)}
      >
        <svg className="wk-chart__svg" viewBox={`0 0 ${width} ${H}`} preserveAspectRatio="none" aria-hidden="true" focusable="false">
          {runs.map(run => {
            const day = days[run.index]
            const x = run.index * SLOT
            const height = run.value > 0 ? Math.max(3, round((run.value / max) * H)) : 0
            return (
              <g key={day.date} data-day={day.date} data-partial={run.partial || undefined}>
                <path className="wk-chart__base" d={`M${x} ${H}L${x + SLOT} ${H}`} vectorEffect="non-scaling-stroke" />
                {height > 0 && <rect className={run.partial ? 'wk-chart__bar wk-chart__bar--partial' : 'wk-chart__bar'} x={x + 1} y={H - height} width={SLOT - 2} height={height} />}
              </g>
            )
          })}
          {cursor !== null && <path className="wk-chart__cursor" d={`M${cursor * SLOT + SLOT / 2} 0L${cursor * SLOT + SLOT / 2} ${H}`} vectorEffect="non-scaling-stroke" />}
        </svg>
      </div>
      <p className="wk-chart__axis" aria-hidden="true">
        <span>{days.length ? formatDay(days[0].date, i18n.language) : ' '}</span>
        <span>{days.length ? formatDay(days[days.length - 1].date, i18n.language) : ' '}</span>
      </p>
    </div>
  )
}
