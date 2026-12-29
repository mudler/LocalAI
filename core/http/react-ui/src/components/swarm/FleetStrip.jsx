/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { SummaryStrip } from '../admin/AdminPage'
import { NO_VALUE, formatRate, formatWholeOrDash } from '../../utils/nodeTelemetry'
import { isDim, niceMax, peakOf, readingOf, stateText, summarizeHistory } from '../../utils/readings'
import { usePhone } from '../../hooks/useSwarm'
import { MiniBars } from './MachineCharts'

// The fleet in one strip: six figures, always all six, each with one line
// under it, so no figure comes and goes with what the cluster reports.
// `summary` is rosterSummary(), `telemetry` fleetTelemetry() and `batch` the
// downsampled hour (useFleetHistory).
export default function FleetStrip({ summary, telemetry, batch, now, pool = false }) {
  const { t } = useTranslation('cluster')
  const phone = usePhone()
  const total = batch?.total
  const live = telemetry.liveTotal !== null
  const partial = telemetry.tpsReporting < telemetry.liveTotal
  const rate = live
    ? { value: telemetry.tps, state: telemetry.tps === null ? 'unreported' : 'live' }
    : readingOf({ key: 'tps', live: telemetry.tps, summary: batch === undefined ? undefined : summarizeHistory(total || null) })
  const detail = summary.attention === 0
    ? t('strip.allClear')
    : [summary.offline > 0 && t('strip.offline', { count: summary.offline }), summary.degraded > 0 && t('strip.degraded', { count: summary.degraded })].filter(Boolean).join(', ')
  const blank = ' '
  const rateNote = live
    ? t(partial ? 'live.partial' : 'telemetry.fromMachines', { reporting: telemetry.tpsReporting, total: telemetry.liveTotal })
    : stateText(rate, t, { now, live: t('live.completed') })
  const items = [
    { key: 'online', label: t(pool ? 'strip.machinesOnline' : 'strip.online'), value: summary.online, unit: t('strip.ofTotal', { total: summary.total }), note: blank },
    { key: 'models', label: t('strip.models'), value: summary.loaded, unit: t(pool ? 'strip.onMachines' : 'strip.onWorkers', { count: summary.hosts }), note: blank },
    { key: 'flight', label: t('strip.inFlight'), value: summary.inFlight, unit: t('strip.requests', { count: summary.inFlight }), note: blank },
    {
      key: 'throughput',
      label: live ? `${t('live.total')} · 10 s` : t('telemetry.throughput'),
      value: <span className="wk-strip__value" data-dim={isDim(rate) || undefined} data-testid="strip-tps">{rate.value === null ? (rate.state === 'loading' ? blank : NO_VALUE) : formatRate(rate.value)}</span>,
      unit: rate.value === null ? '' : 'tok/s',
      note: rateNote || blank,
      extra: <MiniBars history={total} max={niceMax(peakOf([total], 'tps'))} now={now} label={t('telemetry.lastHourTps')} />,
    },
    {
      key: 'power',
      label: t('telemetry.power'),
      value: <span className="wk-strip__value" data-testid="strip-power">{formatWholeOrDash(telemetry.watts)}</span>,
      unit: telemetry.watts === null ? '' : 'W',
      note: telemetry.watts === null ? t('reading.unreported') : t('telemetry.fromMachines', { reporting: telemetry.wattsReporting, total: telemetry.total }),
    },
    {
      key: 'attention', label: t('strip.attention'), value: summary.attention, note: detail,
      tone: summary.attention > 0 ? (summary.offline > 0 ? 'error' : 'warn') : undefined,
    },
  ]
  // On a phone the strip is a 2x2 block: the two counts the subtitle already
  // gives (online, models) make room for the readings.
  const shown = phone ? ['throughput', 'power', 'flight', 'attention'].map(key => items.find(item => item.key === key)) : items
  return <SummaryStrip label={t('strip.label')} items={shown} />
}
