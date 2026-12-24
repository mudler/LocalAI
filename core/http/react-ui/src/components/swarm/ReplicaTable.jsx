/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import ActionMenu from '../ActionMenu'
import ModelRef from '../entity/ModelRef'
import { useModelMenu } from '../entity/useModelMenu'
import { NO_VALUE, formatDecimal, formatRate, readLive, readModelTps, readModelTtft } from '../../utils/nodeTelemetry'
import { ageText } from '../../utils/readings'
import Figure from './Figure'

function stateLevel(state) {
  if (state === 'loaded') return 'ok'
  if (state === 'unloading') return 'warn'
  return 'idle'
}

// A legacy replica reports a rate only when a request ends.
function rateOf(model, { untimed, down, t, now }) {
  if (down) return { value: t('reading.offline'), dim: true }
  const live = readLive(model.live, now)
  if (live) {
    const waiting = live.inFlight > 0 && live.generating === 0
    return {
      value: formatRate(live.output), unit: live.output === null ? '' : 'tok/s',
      sub: t(live.output === null ? 'live.unavailable' : waiting ? 'live.waiting' : 'live.window'),
    }
  }
  const rate = readModelTps(model)
  if (rate > 0) return { value: formatRate(rate), unit: 'tok/s', sub: t('live.completed') }
  if (model.in_flight > 0) return { value: t('reading.working'), sub: t('reading.rateWhenDone') }
  if (untimed) return { value: NO_VALUE, sub: t('reading.unreported') }
  const used = Date.parse(model.last_used)
  // The zero time of a replica nobody used is far in the past.
  return { value: t('reading.idleWord'), sub: used > 0 ? t('reading.used', { age: ageText(used, t, now) }) : '', dim: true }
}

function ttftOf(model, { untimed, down, t }) {
  const ttft = readModelTtft(model)
  if (down) return { value: t('reading.offline'), dim: true }
  if (ttft !== null) return { value: formatDecimal(ttft / 1000, 2), unit: 's' }
  if (untimed || model.live) return { value: NO_VALUE }
  return { value: t('reading.idleWord'), sub: t('reading.noneInFive'), dim: true }
}

// The model replicas on a worker.
export default function ReplicaTable({ models, replicaCounts, untimed, down, now, onLogs, onUnload, onStop }) {
  const { t } = useTranslation('swarm')
  const { t: tc } = useTranslation('cluster')
  const context = { untimed, down, t: tc, now }
  const words = useTranslation('common').t
  const from = useTranslation('nav').t('items.nodes')
  const menu = useModelMenu(from)
  return (
    <table className="wk-mtable">
      <caption className="dk-sr-only">{t('detail.runningModels')}</caption>
      <thead>
        <tr>
          <th scope="col">{t('detail.model')}</th>
          <th scope="col">{t('detail.state')}</th>
          <th scope="col">{tc('telemetry.throughput')}</th>
          <th scope="col">{tc('figure.firstToken')}</th>
          <th scope="col">{t('detail.inFlight')}</th>
          <th scope="col"><span className="dk-sr-only">{t('detail.actions')}</span></th>
        </tr>
      </thead>
      <tbody>
        {models.map(model => {
          const n = (model.replica_index ?? 0) + 1
          const processKey = `${model.model_name}#${model.replica_index ?? 0}`
          return (
            <tr key={model.id || processKey} data-row>
              <td className="wk-mtable__name">
                <span className="dk-mono"><ModelRef name={model.model_name} from={from} />{replicaCounts[model.model_name] > 1 && <span className="dk-chip dk-chip--sm sw-rep" aria-label={`replica ${n}`} title={t('detail.replicaTitle', { n })}>rep {n}</span>}</span>
                <span className="wk-sub">{model.backend_type || ' '}</span>
              </td>
              <td data-label={t('detail.state')}><span className="sw-state" data-level={stateLevel(model.state)}>{t(`modelState.${model.state}`, model.state)}</span></td>
              <td data-label={tc('telemetry.throughput')} data-testid="model-tps"><Figure {...rateOf(model, context)} /></td>
              <td data-label={tc('figure.firstToken')} data-testid="model-ttft"><Figure {...ttftOf(model, context)} /></td>
              <td data-label={t('detail.inFlight')} className="dk-mono">{model.in_flight ?? 0}</td>
              <td className="wk-mtable__acts">
                <ActionMenu
                  compact
                  ariaLabel={words('entity.replicaMenu', { name: model.model_name, n })}
                  triggerLabel={words('entity.replicaMenuTrigger', { name: model.model_name, n })}
                  items={menu({
                    name: model.model_name,
                    onLogs: () => onLogs(model),
                    stops: [
                      { key: 'unload', icon: 'stop', label: words('entity.unloadWorker'), onClick: () => onUnload(model) },
                      { key: 'stop', icon: 'stop', label: words('entity.stopEverywhere'), danger: true, onClick: invoker => onStop(model, invoker) },
                    ],
                  })}
                />
              </td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}
