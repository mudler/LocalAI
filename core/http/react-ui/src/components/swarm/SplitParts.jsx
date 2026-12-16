/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Button, Callout, StatusChip } from '../ui'
import ConfirmDialog from '../ConfirmDialog'
import RelayLimitsDialog from '../p2psettings/RelayLimitsDialog'
import SplitServerSetup from './SplitServerSetup'
import { cutLimits, pathOf, relayOf } from './splitWorkersModel'
import { shortPeer } from '../../utils/p2p'

// The pieces of the model-split workers that the Workers roster and the panel
// of a single install share. `m` is useSplitManagement().

// The one notice of the group, the most important first: two stacked warnings
// push the list off a phone screen, and the first one is the one to fix first.
// It can be dismissed; the same notice about another worker shows again.
export function SplitCallout({ m }) {
  const { t } = useTranslation('swarm')
  const { callout, sum, idle, waiting, refused } = m
  if (!callout) return null
  const names = list => list.map(w => w.label || shortPeer(w.peer_id)).join(', ')
  const notices = {
    noServer: () => ({ id: 'no-server', title: t('split.noServerTitle'), body: t('split.noServerBody') }),
    refused: () => ({
      id: 'relay-refused',
      title: t('split.relayRefusedTitle'),
      body: t('split.relayRefusedBody', { names: refused.map(w => w.node_name || w.node_id).filter((v, i, a) => a.indexOf(v) === i).join(', '), reason: relayOf(refused[0]).reason }),
    }),
    limited: () => ({ id: 'limited', title: t('split.limitedTitle'), body: t('split.limitedBody') }),
    cut: () => ({ id: 'cut', title: t('split.cutTitle'), body: t('split.cutBody', { names: names(sum.cut) }) }),
    offline: () => ({ id: 'offline', title: t('split.offlineTitle'), body: t('split.offlineBody', { names: names(waiting) }) }),
    unattached: () => ({ id: 'unattached', title: t('split.unattachedTitle'), body: t('split.unattachedBody', { names: names(idle) }) }),
    slow: () => ({ id: 'slow', tone: 'info', title: t('split.slowTitle'), body: t('split.slowBody', { names: names(sum.slow) }) }),
  }
  const { id, tone = 'warn', title, body } = notices[callout]()
  return (
    <Callout
      tone={tone} title={title} testId={`split-${id}-callout`} className="wk-notice"
      actions={(
        <>
          {callout === 'noServer' && <Button size="sm" onClick={m.openSetup} data-testid="split-setup-open">{t('splitServer.open')}</Button>}
          <Button size="sm" variant="ghost" icon="close" aria-label={t('split.dismiss')} title={t('split.dismiss')} onClick={m.dismiss} data-testid="split-notice-dismiss" />
        </>
      )}
    >
      {body}
    </Callout>
  )
}

// The dialogs a split worker can open: the quick setup of a split server, the
// limits of a relay, and the confirm of a revoke.
export function SplitDialogs({ m, addToast }) {
  const { t } = useTranslation('swarm')
  const { split, revoking } = m
  return (
    <>
      {m.setup && (
        <SplitServerSetup
          nodes={m.nodeList} workers={split.workers} addToast={addToast}
          onClose={m.closeSetup} onDone={() => { split.refetch(); m.reloadNodes?.() }}
        />
      )}
      {m.limitsOf && <RelayLimitsDialog relay={m.limitsOf} addToast={addToast} onSaved={split.refetch} onClose={m.closeLimits} />}
      <ConfirmDialog
        open={Boolean(revoking)}
        title={t('split.revokeTitle', { name: revoking ? m.nameOf(revoking) : '' })}
        message={t('split.revokeBody')}
        confirmLabel={t('split.revokeConfirm')}
        pendingLabel={t('split.revoking')}
        pending={m.revokeBusy}
        danger
        onConfirm={m.revoke}
        onCancel={m.cancelRevoke}
      />
    </>
  )
}

// The node a worker is attached to, as a choice: this instance, or a backend
// node of the cluster. A node that left the list keeps its entry.
export function NodePicker({ worker, name, choices, busy, onChange, testId }) {
  const { t } = useTranslation('swarm')
  return (
    <select
      className="dk-select sw-split-node" value={worker.node_id || ''} disabled={busy}
      aria-label={t('split.nodeLabel', { name })} onChange={event => onChange(worker, event.target.value)}
      data-testid={testId}
    >
      <option value="">{t('split.thisServer')}</option>
      {worker.node_id && !choices.some(n => n.id === worker.node_id) && (
        <option value={worker.node_id}>{worker.node_name || worker.node_id}</option>
      )}
      {choices.map(n => <option key={n.id} value={n.id}>{n.name}</option>)}
    </select>
  )
}

// Whether the relays of this instance admit the node of a worker, and, for a
// node that is offline, that the worker waits for it. The reason of a refused
// node is in the callout and in the title of the chip.
export function NodeRelay({ worker, testId }) {
  const { t } = useTranslation('swarm')
  const relay = relayOf(worker)
  if (!worker.node_id) return null
  return (
    <span className="sw-split-relay" data-testid={testId}>
      {worker.node_offline && <StatusChip tone="warn" dot>{t('split.nodeOffline')}</StatusChip>}
      {relay && <StatusChip tone={relay.tone} dot title={relay.reason || undefined}>{t(`split.relay.${relay.key}`)}</StatusChip>}
    </span>
  )
}

// How the server reaches a worker now, with the round trip.
export function PathChip({ worker }) {
  const { t } = useTranslation('swarm')
  const path = pathOf(worker)
  if (path.key === 'none') return <span className="sw-unknown">-</span>
  return (
    <span className="sw-split-path">
      <StatusChip tone={worker.path?.kind === 'relayed' ? 'warn' : 'ok'} dot>{t(`split.path.${path.key}`, { relay: path.relay })}</StatusChip>
      {path.rtt && <span className="sw-hint">{t('split.path.rtt', { ms: path.rtt })}</span>}
      {cutLimits(worker).length > 0 && <span className="sw-hint">{t('split.cutHint', { limits: cutLimits(worker).join(', ') })}</span>}
    </span>
  )
}
