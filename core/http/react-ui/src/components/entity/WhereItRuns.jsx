/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { nodesApi } from '../../utils/api'
import { useNodeList, useReplicas } from '../../hooks/useSwarm'
import { usePolling } from '../../hooks/usePolling'
import { replicaLogsPath, workerPath } from '../../utils/entityLinks'
import { hardwareOf } from '../../utils/workerStatus'
import { isDown } from '../../utils/swarm'
import ActionMenu from '../ActionMenu'
import ConfirmDialog from '../ConfirmDialog'
import WorkerRef from './WorkerRef'
import '../../pages/swarm.css'
import '../../pages/workers.css'
import './entity.css'

// The replicas of one model across the cluster, one row each, with the worker
// that holds it.
export default function WhereItRuns({ modelName, addToast }) {
  // `cluster` holds the words hardwareOf() asks for.
  const { t } = useTranslation(['swarm', 'cluster'])
  const words = useTranslation('common').t
  const tm = useTranslation('models').t
  const navigate = useNavigate()
  const { nodes, status } = useNodeList({ interval: 10000 })
  const { rows, state, load } = useReplicas()
  const [confirm, setConfirm] = useState(null)
  useEffect(() => { void load() }, [load])
  const reread = useCallback(() => load(true), [load])
  usePolling(reread, 10000, { immediate: false })

  const byId = new Map(nodes.map(node => [node.id, node]))
  const replicas = rows.filter(row => row.model_name === modelName)

  const unload = async () => {
    const { nodeId } = confirm
    setConfirm(null)
    try {
      await nodesApi.unloadModel(nodeId, modelName)
      addToast(t('toast.unloaded', { name: modelName }), 'success')
    } catch (error) {
      addToast(error.message, 'error')
    }
    await reread()
  }

  let body
  if (state === 'error' || status === 'error') body = <p className="dk-hint" role="alert">{tm('page.where.failed')}</p>
  else if (state !== 'loaded' || status === 'loading') body = <span className="dk-skeleton dk-skeleton--line" role="status" aria-label={tm('page.where.loading')} />
  else if (replicas.length === 0) body = <p className="dk-hint">{tm('page.where.none')}</p>
  else {
    body = (
      <table className="wk-mtable entity-where">
        <caption className="dk-sr-only">{tm('page.where.title')}</caption>
        <thead>
          <tr>
            <th scope="col">{tm('page.where.worker')}</th>
            <th scope="col">{t('detail.state')}</th>
            <th scope="col">{t('detail.inFlight')}</th>
            <th scope="col"><span className="dk-sr-only">{t('detail.actions')}</span></th>
          </tr>
        </thead>
        <tbody>
          {replicas.map(replica => {
            const node = byId.get(replica.node_id)
            const name = node?.name || replica.node_name || replica.node_id
            const n = (replica.replica_index ?? 0) + 1
            const down = node ? isDown(node) : false
            const level = down ? 'warn' : replica.state === 'loaded' ? 'ok' : replica.state === 'unloading' ? 'warn' : 'idle'
            return (
              <tr key={replica.id || `${replica.node_id}#${n}`} data-row>
                <td className="wk-mtable__name">
                  <span className="dk-mono"><WorkerRef id={replica.node_id} name={name} /></span>
                  <span className="wk-sub">
                    {[node && hardwareOf(node, t), down && tm('page.where.notAnswering'), t('detail.replicaShort', { n })].filter(Boolean).join(' · ')}
                  </span>
                </td>
                <td data-label={t('detail.state')}>
                  <span className="sw-state" data-level={level}>{down ? tm('page.where.unknown') : t(`modelState.${replica.state}`, replica.state)}</span>
                </td>
                <td data-label={t('detail.inFlight')} className="dk-mono">{replica.in_flight ?? 0}</td>
                <td className="wk-mtable__acts">
                  <ActionMenu
                    compact
                    ariaLabel={words('entity.replicaMenu', { name, n })}
                    triggerLabel={words('entity.replicaMenuTrigger', { name, n })}
                    items={[
                      { key: 'open', icon: 'server', label: words('entity.openWorker'), onClick: () => navigate(workerPath(replica.node_id)) },
                      { key: 'logs', icon: 'terminal', label: words('entity.viewLogs'), onClick: () => navigate(replicaLogsPath(replica.node_id, modelName, replica.replica_index)) },
                      { divider: true },
                      { key: 'unload', icon: 'stop', label: words('entity.unloadWorker'), onClick: () => setConfirm({ nodeId: replica.node_id, node: name, inFlight: replica.in_flight ?? 0 }) },
                    ]}
                  />
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    )
  }

  return (
    <section aria-labelledby="entity-where-h" data-testid="model-where">
      <h2 className="entity-h" id="entity-where-h">{tm('page.where.title')}</h2>
      {body}
      <ConfirmDialog
        open={!!confirm}
        title={t('unload.title')}
        message={confirm ? t(confirm.inFlight > 0 ? 'unload.busy' : 'unload.message', { name: modelName, node: confirm.node, count: confirm.inFlight }) : ''}
        confirmLabel={t('unload.confirm')}
        danger
        onConfirm={unload}
        onCancel={() => setConfirm(null)}
      />
    </section>
  )
}
