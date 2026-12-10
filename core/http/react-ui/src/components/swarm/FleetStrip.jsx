/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { SummaryStrip } from '../admin/AdminPage'
import { formatDecimal, formatRate, formatWholeOrDash, hasSeries } from '../../utils/nodeTelemetry'
import { usePhone } from '../../hooks/useSwarm'
import Sparkline from '../Sparkline'

// The fleet in one slim strip under the header: how many workers are online,
// how many models are loaded and on how many workers, the requests in flight,
// the generated tokens per second and the power draw of the workers that
// report them, and how many workers need a look. `summary` is rosterSummary();
// `telemetry` is fleetTelemetry() and `history` the summed last hour of the
// rate. Throughput and power are left out when no worker reports them.
export default function FleetStrip({ summary, telemetry, history = [] }) {
  const { t } = useTranslation('cluster')
  const phone = usePhone()
  const detail = summary.attention === 0
    ? t('strip.allClear')
    : [summary.offline > 0 && t('strip.offline', { count: summary.offline }), summary.degraded > 0 && t('strip.degraded', { count: summary.degraded })].filter(Boolean).join(', ')
  const items = [
    { key: 'online', label: t('strip.online'), value: summary.online, unit: t('strip.ofTotal', { total: summary.total }) },
    { key: 'models', label: t('strip.models'), value: summary.loaded, unit: t('strip.onWorkers', { count: summary.hosts }) },
    { key: 'flight', label: t('strip.inFlight'), value: summary.inFlight, unit: t('strip.requests', { count: summary.inFlight }) },
  ]
  if (telemetry && telemetry.tps !== null) {
    items.push({
      key: 'throughput', label: t('telemetry.throughput'), value: formatRate(telemetry.tps), unit: 'tok/s',
      extra: hasSeries(history) ? <Sparkline points={history} className="spark--strip" label={t('telemetry.lastHourTps')} /> : null,
    })
  }
  if (telemetry && telemetry.watts !== null) {
    items.push({
      key: 'power', label: t('telemetry.powerDraw'), value: formatWholeOrDash(telemetry.watts), unit: 'W',
      note: (
        <>
          {[
            telemetry.wattsPerTps !== null ? t('telemetry.wattsPerTps', { value: formatDecimal(telemetry.wattsPerTps, 1) }) : null,
            t('telemetry.reporting', { reporting: telemetry.wattsReporting, total: telemetry.total }),
          ].filter(Boolean).join(' · ')}
          <br />
          {t('telemetry.ownReading')}
        </>
      ),
    })
  }
  items.push({ key: 'attention', label: t('strip.attention'), value: summary.attention, unit: detail, tone: summary.attention > 0 ? (summary.offline > 0 ? 'error' : 'warn') : undefined })
  // On a phone the strip is a 2x2 block: with the readings in it, the two
  // counts the subtitle already gives (online, models) make room for them.
  const order = ['throughput', 'power', 'flight', 'attention']
  const shown = phone && items.length > 4 ? order.map(key => items.find(item => item.key === key)).filter(Boolean) : items
  return <SummaryStrip label={t('strip.label')} items={shown} />
}
