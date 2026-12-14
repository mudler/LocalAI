/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link, useOutletContext, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { shortPeer } from '../utils/swarm'
import { splitConnections } from '../utils/workerRoster'
import { useSplitManagement } from '../hooks/useSplitManagement'
import { formatBytes } from '../components/nodes/nodeStatus'
import ConnectionChips from '../components/swarm/ConnectionChips'
import { NodePicker, NodeRelay, PathChip, SplitDialogs } from '../components/swarm/SplitParts'
import { limitsRelay, slowAction, stateOf } from '../components/swarm/splitWorkersModel'
import LoadingSpinner from '../components/LoadingSpinner'
import { Button, StatusChip } from '../components/ui'
import Icon from '../components/Icon'
import './swarm.css'
import './workers.css'

// A model-split worker as a page: how the server reaches it, the node it is
// attached to, and what to do about a slow path. It runs no models of its own
// and has no backends or placement rules, so it has none of the node charts or
// node actions.
export default function SplitWorkerDetail() {
  const { id } = useParams()
  const { addToast } = useOutletContext()
  const { t } = useTranslation('swarm')
  const { t: tc } = useTranslation('cluster')
  const m = useSplitManagement({ addToast })
  const worker = m.split.workers.find(item => String(item.id) === id)
  const back = <Link className="sw-back" to="/app/nodes"><Icon name="arrow-left" /> {t('detail.back')}</Link>

  if (!worker) {
    return (
      <div className="page sw-page wk-detail" data-testid="split-detail-missing">
        {back}
        {m.split.status === 'loading'
          ? <LoadingSpinner size="lg" />
          : <h1 className="sw-title">{t('detail.notFound')}</h1>}
      </div>
    )
  }

  const name = m.nameOf(worker)
  const action = slowAction(worker)
  const busy = m.busy === worker.id
  const { key: state, tone } = stateOf(worker)

  return (
    <div className="page sw-page wk-detail" data-testid="split-detail">
      {back}
      <header className="wk-detail__head">
        <div className="wk-detail__lead">
          <div className="wk-detail__title">
            <h1 className="sw-title dk-mono">{name}</h1>
            <StatusChip tone={tone} dot>{t(`split.state.${state}`)}</StatusChip>
            <StatusChip tone="accent">{tc('roster.splitMark')}</StatusChip>
          </div>
          <p className="wk-detail__meta">
            <span>{t(`split.engine.${worker.engine === 'mlx' ? 'mlx' : 'llama'}`)}</span>
            {worker.memory_bytes > 0 && <span>{formatBytes(worker.memory_bytes)}</span>}
          </p>
        </div>
        <div className="wk-detail__acts">
          {action === 'useAnyway' && <Button variant="primary" busy={busy} onClick={() => m.setSlow(worker, true)} data-testid={`split-use-${worker.id}`}>{t('split.useAnyway')}</Button>}
          {action === 'stopUsing' && <Button busy={busy} onClick={() => m.setSlow(worker, false)} data-testid={`split-stop-${worker.id}`}>{t('split.stopUsing')}</Button>}
          {limitsRelay(worker) && <Button icon="sliders" onClick={() => m.openLimits(limitsRelay(worker))} data-testid={`split-limits-${worker.id}`}>{t('split.relayLimits')}</Button>}
          <Button variant="danger-ghost" onClick={() => m.askRevoke(worker)} data-testid={`split-revoke-${worker.id}`}>{t('split.revoke')}</Button>
        </div>
      </header>
      <p className="sw-note">{tc('inspector.splitNote')}</p>

      <div className="wk-settings">
        <section aria-label={tc('inspector.connections')}>
          <h2 className="sw-h2">{tc('inspector.connections')}</h2>
          <ConnectionChips connections={splitConnections(worker)} />
          <div><PathChip worker={worker} /></div>
          {worker.peer_id && <p className="wk-route__line dk-mono" title={worker.peer_id}>{t('inspector.peer')}: {shortPeer(worker.peer_id)}</p>}
          {worker.error && <p className="wk-route__line">{worker.error}</p>}
        </section>
        {m.split.distributed && (
          <section aria-label={t('split.col.node')}>
            <h2 className="sw-h2">{t('split.col.node')}</h2>
            <NodePicker worker={worker} name={name} choices={m.choices} busy={busy} onChange={m.attach} testId={`split-node-${worker.id}`} />
            <NodeRelay worker={worker} testId={`split-relay-${worker.id}`} />
            {worker.node_note && !worker.node_id && <p className="wk-route__line" data-testid={`split-note-${worker.id}`}>{worker.node_note}</p>}
          </section>
        )}
      </div>
      <SplitDialogs m={m} addToast={addToast} />
    </div>
  )
}
