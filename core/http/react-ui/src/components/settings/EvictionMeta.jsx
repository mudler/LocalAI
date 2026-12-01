/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useNodeList } from '../../hooks/useSwarm'
import { evictionCounts } from '../nodes/nodeEviction'

// The facts under the cluster switch "Unload idle models to make room": its
// default, and, in distributed mode, how many nodes follow it, always allow it
// or never do it, with the way to the Nodes page to review them.
export default function EvictionMeta({ settings }) {
  const { t } = useTranslation('swarm')
  const cluster = settings?.memory_scope === 'cluster'
  const { nodes, status } = useNodeList({ enabled: cluster })
  const counts = evictionCounts(nodes)
  return (
    <>
      <span>{t('eviction.settings.default')}</span>
      {cluster && status === 'ready' && (
        <>
          <span data-testid="eviction-counts">
            {[t('eviction.settings.follow', { count: counts.follow }), t('eviction.settings.allow', { count: counts.allow }), t('eviction.settings.never', { count: counts.never })].join(', ')}.
          </span>
          <Link className="dk-link" to="/app/nodes">{t('eviction.settings.review')}</Link>
        </>
      )}
    </>
  )
}
