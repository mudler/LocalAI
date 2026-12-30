/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { promptCacheApi, settingsApi } from '../../utils/api'
import { formatBytes } from '../../utils/format'
import {
  clusterCopyState,
  clusterSkips,
  formatBytesUp,
  promptCacheBannerTitle,
  promptCacheMessage,
  promptCacheNeedsSpace,
  promptCacheNumbers,
  promptCacheOffLabel,
  promptCacheOffMessage,
  reclaimCauseLine,
  promptCacheState,
  promptCacheTotal,
  RECLAIM_SETTING_KEY,
  RECLAIM_SETTINGS_LINK,
  reclaimSwitchesLine,
} from '../../utils/promptCache'
import { Button, Callout, StatusChip, useLoad } from '../ui'
import ConfirmDialog from '../ConfirmDialog'
import Icon from '../Icon'
import { useReclaimFlow } from './ReclaimFlow'

// The disk prompt cache of each node: size, free disk, effective cap and
// state, with the Clear button. Admin only (GET /api/prompt-cache). In
// distributed mode each worker is a node, with a total line; a worker that did
// not answer shows why.
//
// A node whose cache is paused or off for lack of disk space gets a banner that
// stays until the disk recovers. It leads with how much to free, says why
// LocalAI did not free it, gives the numbers and, where the server can
// do it (can_reclaim), a "Free space now" button: a dry run first, then a
// confirmation that lists what would be deleted, then the real run.
export default function PromptCacheStatus({ addToast }) {
  const { t } = useTranslation('admin')
  const load = useLoad(() => promptCacheApi.status(), [])
  const [confirm, setConfirm] = useState(false)
  const [clearing, setClearing] = useState(false)
  const flow = useReclaimFlow({ notify: addToast, onDone: () => load.retry() })
  const [turningOn, setTurningOn] = useState(false)

  if (load.status !== 'ready') return null
  const data = load.data || {}
  const nodes = data.nodes || []
  const total = promptCacheTotal(data)
  const several = nodes.length > 1

  const clear = async () => {
    setClearing(true)
    try {
      const res = await promptCacheApi.clear()
      addToast?.(`Cleared ${res.files || 0} cached ${res.files === 1 ? 'prompt' : 'prompts'} (${formatBytes(res.bytes || 0)}).`, 'success')
      load.retry()
    } catch (err) {
      addToast?.(err.message, 'error')
    } finally {
      setClearing(false)
      setConfirm(false)
    }
  }

  // The switch of the automatic reclaim, from the banner: the one setting an
  // action may save, so the person does not leave the page.
  const turnOn = async () => {
    setTurningOn(true)
    try {
      await settingsApi.save({ [RECLAIM_SETTING_KEY]: true })
      addToast?.('Automatic reclaim is on.', 'success')
      load.retry()
    } catch (err) {
      addToast?.(err.message, 'error')
    } finally {
      setTurningOn(false)
    }
  }

  return (
    <div className="st-now" data-testid="settings-prompt-cache">
      <Icon name="hard-drive" aria-hidden="true" />
      <div className="st-now__text">
        {!data.enabled && (
          <p><strong>The disk prompt cache is off.</strong> It needs a data path and the setting below.</p>
        )}
        {nodes.length === 0 && data.enabled && (
          <p><strong>Nothing cached on disk yet.</strong></p>
        )}
        {total && <p data-testid="prompt-cache-total"><strong>{total}</strong></p>}
        <ClusterStore data={data} t={t} />
        {nodes.map(n => {
          const st = n.status || {}
          const s = promptCacheState(st)
          const off = n.enabled === false
          const msg = off ? promptCacheOffMessage(n.off_reason) : promptCacheMessage(st)
          if (n.error && !n.files) {
            return (
              <div key={n.node} data-testid={`prompt-cache-node-${n.node}`}>
                <p>
                  <StatusChip tone="idle" label="No answer" testId="prompt-cache-state" />{' '}
                  <strong>{n.node}</strong>: {n.error === 'offline' ? 'offline. It applies the clears when it is back.' : n.error}
                </p>
              </div>
            )
          }
          return (
            <div key={n.node} data-testid={`prompt-cache-node-${n.node}`}>
              <p>
                {off
                  ? <StatusChip tone="idle" label={promptCacheOffLabel(n.off_reason)} testId="prompt-cache-state" />
                  : <StatusChip tone={s.tone} label={s.label} testId="prompt-cache-state" />}{' '}
                {several && <><strong>{n.node}</strong>: </>}
                <strong>{formatBytes(n.bytes || 0)} in {n.files || 0} {n.files === 1 ? 'entry' : 'entries'}.</strong>{' '}
                {st.total_bytes > 0 && <>Free disk {formatBytes(st.free_bytes)} of {formatBytes(st.total_bytes)}. </>}
                {st.effective_cap_bytes > 0 && <>The cache may grow to {formatBytes(st.effective_cap_bytes)}.</>}
                {st.shares_models_disk && <> It shares the disk with the models, so it never takes the room a download needs.</>}
              </p>
              {!off && data.cluster?.enabled && <ClusterNode node={n} t={t} />}
              {!off && promptCacheNeedsSpace(st) && (
                <SpaceBanner node={n} st={st} several={several} reclaim={data.reclaim} flow={flow} turningOn={turningOn} onTurnOn={turnOn} />
              )}
              {msg && <Callout tone={!off && st.state === 'disabled_disk_full' ? 'error' : 'warn'} testId="prompt-cache-message">{msg}</Callout>}
            </div>
          )
        })}
      </div>
      <Button size="sm" variant="ghost" disabled={clearing || nodes.every(n => !n.files)} onClick={() => setConfirm(true)} data-testid="prompt-cache-clear">
        Clear
      </Button>
      <ConfirmDialog
        open={confirm}
        danger
        title="Clear the disk prompt cache?"
        message={several
          ? 'This deletes the cached prompts of every user and every model on every node. A node that is offline deletes them when it is back. Later requests compute their prompts again.'
          : 'This deletes the cached prompts of every user and every model on this node. Later requests compute their prompts again.'}
        confirmLabel="Clear"
        pending={clearing}
        onConfirm={clear}
        onCancel={() => setConfirm(false)}
      />
      {flow.dialog}
    </div>
  )
}

// The central store of the cluster copy. A frontend that is not distributed
// reports none.
function ClusterStore({ data, t }) {
  const cluster = data.cluster
  const why = clusterCopyState(data)
  if (why) return <Callout tone={why.tone} testId="prompt-cache-cluster-off">{t(why.key)}</Callout>
  if (!cluster?.enabled) return null
  const store = cluster.store || {}
  const values = {
    size: formatBytes(store.bytes || 0),
    max: formatBytes(store.max_bytes || 0),
    files: store.files || 0,
    where: t(`promptCacheCluster.store.${store.kind === 's3' ? 's3' : 'frontends'}`),
  }
  return (
    <div data-testid="prompt-cache-cluster">
      <p><strong>{t(store.max_bytes > 0 ? 'promptCacheCluster.status.storeCapped' : 'promptCacheCluster.status.store', values)}</strong></p>
      <p>{t('promptCacheCluster.status.reads', { pulls: cluster.pulls || 0, hits: cluster.hits || 0, misses: cluster.misses || 0 })}</p>
    </div>
  )
}

// What one node does for the cluster copy, or why it uploads nothing.
function ClusterNode({ node, t }) {
  const cluster = node.cluster
  if (!cluster) return null
  const why = clusterCopyState(node)
  if (why?.key.endsWith('unsupported')) {
    return <p data-testid="prompt-cache-cluster-node">{t(why.key)}</p>
  }
  const skips = clusterSkips(cluster)
  return (
    <div data-testid="prompt-cache-cluster-node">
      {why && <p>{t(why.key)}</p>}
      <p>
        {t('promptCacheCluster.status.node', { files: cluster.backlog_files || 0, size: formatBytes(cluster.backlog_bytes || 0), uploaded: formatBytes(cluster.uploaded_bytes || 0) })}{' '}
        {t('promptCacheCluster.status.reads', { pulls: cluster.pulls || 0, hits: cluster.hits || 0, misses: cluster.misses || 0 })}
        {skips.length > 0 && <>{' '}{t('promptCacheCluster.status.skipped', { list: skips.map(([reason, count]) => t(`promptCacheCluster.skip.${reason}`, { count })).join(', ') })}</>}
      </p>
      {cluster.last_error && (
        <Callout tone="warn" testId="prompt-cache-cluster-error">
          {t('promptCacheCluster.status.lastError', { minutes: Math.round((cluster.last_error_age_ms || 0) / 60000), error: cluster.last_error })}
        </Callout>
      )}
    </div>
  )
}

// The persistent banner of a node that needs disk space: the numbers, what the
// last reclaim did, the switches, and the same actions as the inbox item:
// "Free space now" where the server can run the reclaimer itself (a worker runs
// its own, so the banner links to its Storage tab), "Turn automatic reclaim on" only
// while that setting is off, and a link to the settings.
function SpaceBanner({ node, st, several, reclaim, flow, turningOn, onTurnOn }) {
  const num = promptCacheNumbers(st)
  const on = reclaim ? reclaim.on : true
  const switches = reclaimSwitchesLine(reclaim)
  return (
    <Callout tone={st.state === 'disabled_disk_full' ? 'error' : 'warn'} testId="prompt-cache-banner">
      <strong>{promptCacheBannerTitle(st, several || node.node_id ? node.node : '')}</strong>
      <p data-testid="prompt-cache-banner-cause">{reclaimCauseLine(st, reclaim)}</p>
      <ul data-testid="prompt-cache-banner-numbers">
        <li>Free: {formatBytes(num.free)}{num.total > 0 && <> of {formatBytes(num.total)}</>}</li>
        <li>Low mark: {formatBytes(num.low)} (critical: {formatBytes(num.critical)}), short by {formatBytesUp(num.short)}</li>
        {switches && <li data-testid="prompt-cache-banner-switches">{switches}</li>}
      </ul>
      <p>
        Delete files you do not need on that disk. LocalAI never deletes a model you installed, so remove the ones you no longer use.
        {node.can_reclaim
          ? ' You can also lower the low mark under Advanced disk cache limits below.'
          : ' You can also lower the low mark of this node in its Storage tab. The node runs its own reclaimer, and this server cannot start it.'}
      </p>
      <div className="st-now__actions">
        {node.can_reclaim && on && (
          <Button size="sm" disabled={flow.planning} onClick={flow.start} data-testid="prompt-cache-free-space">
            {flow.planning ? 'Checking' : 'Free space now'}
          </Button>
        )}
        {!node.can_reclaim && node.node_id && (
          <Button size="sm" to={`/app/nodes/${encodeURIComponent(node.node_id)}?tab=storage#node-prompt-cache`} data-testid="prompt-cache-open-node">Open the Storage tab</Button>
        )}
        {!on && (
          <Button size="sm" disabled={turningOn} onClick={onTurnOn} data-testid="prompt-cache-reclaim-on">Turn automatic reclaim on</Button>
        )}
        <Button size="sm" variant="ghost" to={RECLAIM_SETTINGS_LINK} data-testid="prompt-cache-edit-settings">Edit reclaim settings</Button>
      </div>
    </Callout>
  )
}
