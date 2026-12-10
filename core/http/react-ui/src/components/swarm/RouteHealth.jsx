/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { timeAgo } from '../nodes/nodeStatus'
import { StatusChip } from '../ui'

// One route of a worker with its own health: the weight it carries in the
// preference, the round trip or the path it takes, and why it fails when it
// does.
export default function RouteHealth({ connection, weight, node }) {
  const { t } = useTranslation('cluster')
  const bits = []
  if (weight !== undefined) bits.push(t('inspector.weight', { weight }))
  if (connection.kind === 'p2p' && connection.pathKey) bits.push(t(`conn.path.${connection.pathKey}`, { relay: connection.relay || '' }))
  if (connection.rtt) bits.push(t('conn.rtt', { ms: connection.rtt }))
  if (connection.kind !== 'p2p' && connection.state === 'live' && node?.last_heartbeat) bits.push(t('inspector.heartbeat', { ago: timeAgo(node.last_heartbeat) }))
  if (connection.state !== 'live' && connection.reason) bits.push(connection.reason)
  const tone = connection.state === 'down' && connection.tone === 'error' ? 'warn' : connection.tone
  return (
    <li className="wk-route" data-kind={connection.kind} data-state={connection.state} data-testid="route-health">
      <div className="wk-route__head">
        <b>{t(`conn.name.${connection.kind}`)}</b>
        <StatusChip tone={tone} dot>{t(`conn.state.${connection.state}`)}</StatusChip>
        {connection.limited && <StatusChip tone="warn" title={t('conn.limitedHint')}>{t('conn.limited')}</StatusChip>}
      </div>
      {bits.length > 0 && <p className="wk-route__line">{bits.join(' · ')}</p>}
    </li>
  )
}
