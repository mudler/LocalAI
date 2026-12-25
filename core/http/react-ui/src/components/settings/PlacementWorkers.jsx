/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link, useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useNodeList } from '../../hooks/useSwarm'
import { workerCounts } from '../../utils/localPlacement'

// The fact under "Inference placement": how many workers can take a load now.
// It is what decides whether the choice matters today, so it sits beside it.
// With no worker on an instance that accepts workers (--accept-workers), the
// link leads straight to the step that adds one.
export default function PlacementWorkers() {
  const { t } = useTranslation('swarm')
  const { nodes, status } = useNodeList()
  const features = useOutletContext()?.features
  if (status !== 'ready') return null
  const { total, healthy } = workerCounts(nodes)
  if (total === 0 && features?.worker_pool === true) {
    return (
      <>
        <span data-testid="placement-workers">{t('localMachine.noWorkers')}</span>
        <Link className="dk-link" to="/app/nodes/add" data-testid="placement-add-worker">{t('localMachine.addWorker')}</Link>
      </>
    )
  }
  return (
    <>
      <span data-testid="placement-workers">
        {total === 0 ? t('localMachine.noWorkers') : t('localMachine.workers', { count: total, healthy })}
      </span>
      <Link className="dk-link" to="/app/nodes">{t('localMachine.openWorkers')}</Link>
    </>
  )
}
