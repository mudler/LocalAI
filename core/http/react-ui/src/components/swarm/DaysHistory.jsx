/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useDailyHistory } from '../../hooks/useTelemetryHistory'
import { DAY_RANGES, changePercent, formatDay, formatEnergy, formatTokens } from '../../utils/history'
import { NO_VALUE, formatDecimal, formatRate } from '../../utils/nodeTelemetry'
import { LoadError, Segmented } from '../ui'
import DayChart from './DayChart'
import Figure from './Figure'

// The stored history, day by day: of one worker, of this machine ('local') or
// of all workers ('cluster'). The last 7 days stand against the 7 before.
export default function DaysHistory({ source }) {
  const { t, i18n } = useTranslation('cluster')
  const [range, setRange] = useState(30)
  const { data, error, retry } = useDailyHistory(source, range)
  const cluster = source === 'cluster'

  if (error) return <LoadError title={t('history.loadFailed')} error={error} onRetry={retry} testId="history-error" />
  if (data && !data.stored) return <p className="wk-history__note" data-testid="history-off">{t('history.notStored')}</p>

  const days = data?.days || []
  const tokens = value => ({ value: formatTokens(value, i18n.language), unit: '' })
  const speed = value => ({ value: formatRate(value), unit: 'tok/s' })
  const seconds = value => ({ value: formatDecimal(value / 1000, 2), unit: 's' })

  // A headline figure with its change on the week before.
  const headline = (id, label, key, format) => {
    const now = data?.last7.summary?.[key] ?? null
    const before = data?.previous7.summary?.[key] ?? null
    const change = changePercent(now, before)
    const text = !data ? { value: '', unit: '' } : now === null ? { value: NO_VALUE, unit: '' } : format(now)
    const sub = !data ? '' : change === null
      ? t('history.noPrevious')
      : t('history.change', { change: `${change > 0 ? '+' : ''}${change}%`, before: [format(before).value, format(before).unit].filter(Boolean).join(' ') })
    return <Figure testId={`week-${id}`} label={label} value={text.value} unit={text.unit} sub={sub} />
  }
  const empty = data && days.every(day => !day.summary)

  return (
    <div className="wk-history" data-testid="days-history">
      <div className="wk-history__head">
        <section className="wk-history__week" aria-label={t('history.week')}>
          <h2 className="wk-history__title">{t('history.week')}</h2>
          {headline('tokens', t('history.tokens'), 'tokens', tokens)}
          {headline('speed', t('history.speed'), 'speed', speed)}
        </section>
        <Segmented
          mode="radio" label={t('history.range')} value={range} onChange={setRange} itemTestId="range-"
          options={DAY_RANGES.map(n => ({ id: n, label: t('history.days', { count: n }) }))}
        />
      </div>
      <p className="wk-history__note" data-testid="history-note">
        {!data ? ' ' : empty ? t('history.empty') : t('history.coverage', { last: data.last7.daysWithData, previous: data.previous7.daysWithData })}
      </p>

      <section className="wk-band" aria-label={t('history.charts')}>
        <DayChart id="tokens" title={cluster ? t('history.clusterTokens') : t('history.tokensPerDay')} days={days} valueOf={day => day.summary?.tokens} format={tokens} />
        <DayChart id="speed" title={t('history.speedShort')} days={days} valueOf={day => day.summary?.speed} format={speed} />
        <DayChart id="ttft" title={t('history.firstToken')} days={days} valueOf={day => day.summary?.ttft50} format={seconds} floor={100} />
        <DayChart id="energy" title={t('history.energy')} days={days} valueOf={day => day.summary?.energy} format={formatEnergy} />
      </section>
      <p className="wk-history__note">{t('history.legend')}</p>

      {cluster && <WorkerTotals workers={data?.workers || []} />}

      <details className="wk-history__table">
        <summary>{t('history.table')}</summary>
        <table className="wk-mtable wk-totals">
          <thead>
            <tr>
              <th scope="col">{t('history.day')}</th>
              <th scope="col">{t('history.tokens')}</th>
              <th scope="col">{t('history.speed')}</th>
              <th scope="col">{t('history.firstToken')}</th>
              <th scope="col">{t('history.energy')}</th>
            </tr>
          </thead>
          <tbody>
            {[...days].reverse().map(day => (
              <tr key={day.date} data-row>
                <td className="wk-mtable__name"><span>{formatDay(day.date, i18n.language)}{day.partial && day.summary ? ` · ${t('history.partial')}` : ''}</span></td>
                <SummaryCells summary={day.summary} t={t} language={i18n.language} />
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </div>
  )
}

function SummaryCells({ summary, t, language }) {
  const energy = formatEnergy(summary?.energy)
  return (
    <>
      <td data-label={t('history.tokens')}>{formatTokens(summary?.tokens, language)}</td>
      <td data-label={t('history.speed')}>{summary?.speed == null ? NO_VALUE : `${formatRate(summary.speed)} tok/s`}</td>
      <td data-label={t('history.firstToken')}>{summary?.ttft50 == null ? NO_VALUE : `${formatDecimal(summary.ttft50 / 1000, 2)} s`}</td>
      <td data-label={t('history.energy')}>{`${energy.value} ${energy.unit}`.trim()}</td>
    </>
  )
}

function WorkerTotals({ workers }) {
  const { t, i18n } = useTranslation('cluster')
  return (
    <section className="wk-section" aria-label={t('history.perWorker')}>
      <h2 className="wk-history__title">{t('history.perWorker')}</h2>
      <table className="wk-mtable wk-totals" data-testid="history-workers">
        <thead>
          <tr>
            <th scope="col">{t('roster.worker')}</th>
            <th scope="col">{t('history.tokens')}</th>
            <th scope="col">{t('history.speed')}</th>
            <th scope="col">{t('history.firstToken')}</th>
            <th scope="col">{t('history.energy')}</th>
          </tr>
        </thead>
        <tbody>
          {workers.map(worker => (
            <tr key={worker.id} data-row data-entity={worker.name || worker.id}>
              <td className="wk-mtable__name">
                <span>{worker.removed ? <span className="dk-mono">{worker.name || worker.id}</span> : <Link className="dk-link dk-mono" to={`/app/nodes/${encodeURIComponent(worker.id)}?tab=history`}>{worker.name || worker.id}</Link>}</span>
                <span className="wk-totals__sub">{[worker.removed ? t('history.removed') : null, t('history.daysWithData', { count: worker.daysWithData })].filter(Boolean).join(' · ')}</span>
              </td>
              <SummaryCells summary={worker.summary} t={t} language={i18n.language} />
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  )
}
