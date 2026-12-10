/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { cssVars } from '../../utils/modelLedger'
import {
  NO_VALUE, energyPerKTokens, formatCount, formatDecimal, formatRate, formatWholeOrDash, hasSeries, series, tempLevel, vramLevel, wattsPerTps,
} from '../../utils/nodeTelemetry'
import { formatBytes } from '../nodes/nodeStatus'
import { StatusChip } from '../ui'
import Sparkline from '../Sparkline'
import './telemetry.css'

const GRAPH_ALT = { tps: 'telemetry.graphAltTps', watts: 'telemetry.graphAltPower', gpu: 'telemetry.graphAltGpu' }

// The graph of a tile: the last hour of one series, with a text alternative
// that names the series and its range. Nothing is drawn when the history has too few points.
export function HistoryGraph({ history, field, className = '', label }) {
  const { t } = useTranslation('cluster')
  const values = series(history, field)
  if (!hasSeries(values)) return null
  const numbers = values.filter(value => value !== null)
  const alt = label ?? t(GRAPH_ALT[field], { min: formatRate(Math.min(...numbers)), max: formatRate(Math.max(...numbers)) })
  return <Sparkline points={values} label={alt} className={className} />
}

function Tile({ id, label, value, unit, flag, graph, notes, level, wide, children }) {
  return (
    <div className={`wk-hero__tile${wide ? ' wk-hero__tile--wide' : ''}`} data-testid={`tile-${id}`}>
      <span className="wk-hero__label">{label}</span>
      <b className="wk-hero__value" data-level={level || undefined}>
        <span data-testid={`tile-${id}-value`}>{value}</span>
        {unit && <small>{unit}</small>}
        {flag}
      </b>
      {graph}
      {children}
      {notes && notes.map(note => <span key={note} className="wk-hero__note">{note}</span>)}
    </div>
  )
}

// The four tiles at the top of a worker page and of the This machine page:
// throughput, power, GPU and VRAM. Both pages pass the same readings, so the
// two never differ. `reading` is readTelemetry(), `memory` is memoryOf(),
// `history` is readHistory() or null, and `fleet` says which readings any
// worker reports: a tile is left out only when nothing reports it, and the
// tiles of a worker that lacks a value show a dash.
export default function TelemetryTiles({ reading, memory, history, fleet, host = false, vramNote }) {
  const { t } = useTranslation('cluster')
  const showTps = reading.tps !== null || reading.promptTps !== null || reading.ttftP50 !== null || fleet?.tps
  const showPower = reading.watts !== null || fleet?.power
  const showGpu = reading.gpuPercent !== null || reading.tempC !== null || fleet?.gpu
  const showVram = memory?.kind === 'gpu'
  if (!showTps && !showPower && !showGpu && !showVram) return null

  const perToken = wattsPerTps(reading.watts, reading.tps)
  const energy = energyPerKTokens(reading.watts, reading.tps)
  const hot = tempLevel(reading.tempC)
  const vramPercent = showVram ? Math.round(memory.usagePercent) : null
  const full = vramLevel(vramPercent)
  const ttft = reading.ttftP50 === null ? null : reading.ttftP50 / 1000

  return (
    <section className="wk-hero" aria-label={t('telemetry.label')} data-testid="telemetry-tiles">
      {showTps && (
        <Tile
          id="throughput" wide label={t('telemetry.throughput')} value={formatRate(reading.tps)} unit={`tok/s ${t('telemetry.generated')}`}
          graph={<HistoryGraph history={history} field="tps" className="spark--hero" />}
          notes={[
            [t('telemetry.prompt', { value: formatCount(reading.promptTps) }), t('telemetry.firstToken', { value: formatDecimal(ttft, 2) })].join(' · '),
            t('telemetry.windows'),
          ]}
        />
      )}
      {showPower && (
        <Tile
          id="power" label={t('telemetry.power')} value={formatWholeOrDash(reading.watts)} unit="W"
          graph={<HistoryGraph history={history} field="watts" className="spark--hero" />}
          notes={[
            host ? t('telemetry.ownReadingHost') : t('telemetry.ownReading'),
            [t('telemetry.wattsPerTps', { value: formatDecimal(perToken, 1) }), t('telemetry.energy', { value: formatDecimal(energy, 2) })].join(' · '),
          ]}
        />
      )}
      {showGpu && (
        <Tile
          id="gpu" label="GPU" value={reading.gpuPercent === null ? NO_VALUE : `${Math.round(reading.gpuPercent)}`} unit={reading.gpuPercent === null ? '' : '%'}
          level={hot}
          flag={(
            <span className="wk-hero__aside" data-testid="tile-gpu-temp">
              {reading.tempC === null ? `· ${NO_VALUE}` : `· ${Math.round(reading.tempC)} °C`}
              {hot && <StatusChip tone="error">{t('telemetry.hot')}</StatusChip>}
            </span>
          )}
          graph={<HistoryGraph history={history} field="gpu" className="spark--hero" />}
        />
      )}
      {showVram && (
        <Tile
          id="vram" wide label="VRAM" value={`${vramPercent}`} unit={`% · ${formatBytes(memory.used)} / ${formatBytes(memory.total)}`} level={full}
          flag={full ? <StatusChip tone="error">{t('telemetry.nearlyFull')}</StatusChip> : null}
          notes={vramNote ? [vramNote] : null}
        >
          <span className="dk-meter wk-hero__meter" role="img" aria-label={`VRAM: ${vramPercent}%`}>
            <span className={`dk-meter-seg${full ? ' dk-meter-seg--error' : vramPercent >= 75 ? ' dk-meter-seg--warn' : ''}`} style={cssVars({ '--dk-w': `${Math.min(100, vramPercent)}%` })} />
          </span>
        </Tile>
      )}
    </section>
  )
}
