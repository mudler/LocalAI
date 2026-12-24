/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { promptCacheApi } from '../../utils/api'
import { formatBytes } from '../../utils/format'
import {
  promptCacheBannerTitle,
  promptCacheMessage,
  promptCacheNeedsSpace,
  promptCacheNumbers,
  promptCacheOffLabel,
  promptCacheOffMessage,
  promptCacheReclaimedLine,
  promptCacheState,
  promptCacheTotal,
  reclaimErrorMessage,
  reclaimPlanLines,
  reclaimPlanOutcome,
} from '../../utils/promptCache'
import { Button, Callout, StatusChip, useLoad } from '../ui'
import ConfirmDialog from '../ConfirmDialog'
import Icon from '../Icon'

// The disk prompt cache of each node: size, free disk, effective cap and
// state, with the Clear button. Admin only (GET /api/prompt-cache). In
// distributed mode each worker is a node, with a total line; a worker that did
// not answer shows why.
//
// A node whose cache is paused or off for lack of disk space gets a banner that
// stays until the disk recovers. It gives the numbers and, where the server can
// do it (can_reclaim), a "Free space now" button: a dry run first, then a
// confirmation that lists what would be deleted, then the real run.
export default function PromptCacheStatus({ addToast }) {
  const load = useLoad(() => promptCacheApi.status(), [])
  const [confirm, setConfirm] = useState(false)
  const [clearing, setClearing] = useState(false)
  // The dry run that the confirm dialog shows: null when closed.
  const [plan, setPlan] = useState(null)
  const [planning, setPlanning] = useState(false)
  const [reclaiming, setReclaiming] = useState(false)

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

  // "Free space now": ask for a dry run, and open the confirmation with its
  // list. Nothing is deleted before the person confirms.
  const planReclaim = async () => {
    setPlanning(true)
    try {
      const report = await promptCacheApi.reclaim(true)
      if (!report.items?.length) {
        addToast?.('LocalAI has nothing of its own to free here. Free disk space on the node, or lower "Low free space" in the settings below.', 'info')
      } else {
        setPlan(report)
      }
    } catch (err) {
      addToast?.(reclaimErrorMessage(err), 'error')
    } finally {
      setPlanning(false)
    }
  }

  const reclaim = async () => {
    setReclaiming(true)
    try {
      const report = await promptCacheApi.reclaim(false)
      const done = (report.items || []).filter(i => i.deleted)
      addToast?.(`Freed ${formatBytes(report.freed || 0)} in ${done.length} ${done.length === 1 ? 'file' : 'files'}.`, 'success')
      load.retry()
    } catch (err) {
      addToast?.(reclaimErrorMessage(err), 'error')
    } finally {
      setReclaiming(false)
      setPlan(null)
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
              {!off && promptCacheNeedsSpace(st) && (
                <SpaceBanner node={n} st={st} several={several} planning={planning} onFree={planReclaim} />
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
      <ConfirmDialog
        open={!!plan}
        danger
        title="Free space now?"
        message={plan && <ReclaimPlan report={plan} />}
        confirmLabel="Delete and free space"
        pendingLabel="Freeing space"
        pending={reclaiming}
        onConfirm={reclaim}
        onCancel={() => setPlan(null)}
      />
    </div>
  )
}

// The persistent banner of a node that needs disk space: the numbers, what the
// last reclaim did, what to do, and the button when the server can run the
// reclaimer itself.
function SpaceBanner({ node, st, several, planning, onFree }) {
  const num = promptCacheNumbers(st)
  const last = promptCacheReclaimedLine(st)
  return (
    <Callout tone={st.state === 'disabled_disk_full' ? 'error' : 'warn'} testId="prompt-cache-banner">
      <strong>{promptCacheBannerTitle(st)}</strong>
      {several && <> ({node.node})</>}
      <ul data-testid="prompt-cache-banner-numbers">
        <li>Free: {formatBytes(num.free)}{num.total > 0 && <> of {formatBytes(num.total)}</>}</li>
        <li>Low mark: {formatBytes(num.low)} (critical: {formatBytes(num.critical)}), short by {formatBytes(num.short)}</li>
        {last && <li>{last}</li>}
      </ul>
      <p>
        Free disk space on the node, or change the marks under Advanced disk cache limits below.
        LocalAI also frees its own leftovers by itself while the reclaimer is on.
      </p>
      {node.can_reclaim && (
        <Button size="sm" disabled={planning} onClick={onFree} data-testid="prompt-cache-free-space">
          {planning ? 'Checking' : 'Free space now'}
        </Button>
      )}
    </Callout>
  )
}

// What a dry run would delete, by tier, for the confirmation.
function ReclaimPlan({ report }) {
  const lines = reclaimPlanLines(report)
  return (
    <div data-testid="prompt-cache-reclaim-plan">
      <p>LocalAI deletes only its own files, from the cheapest to lose to the dearest, and stops once the disk is above the low mark. This is what it would delete:</p>
      <ul>
        {lines.map(l => (
          <li key={l.id} data-testid={`prompt-cache-reclaim-${l.id}`}>
            <strong>{l.label}</strong>: {l.files} {l.files === 1 ? 'item' : 'items'}, {formatBytes(l.bytes)}
            {l.names.length > 0 && <> ({l.names.join(', ')}{l.files > l.names.length ? ', ...' : ''})</>}
          </li>
        ))}
      </ul>
      <p>{reclaimPlanOutcome(report)}</p>
    </div>
  )
}
