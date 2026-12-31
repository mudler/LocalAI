/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { formatBytes } from '../utils/format'
import { cssVars } from '../utils/modelLedger'
import Icon from './Icon'
import { Button } from './ui'
import { isAddonInstallOp, needsApproval } from '../utils/addonQueue'
import { fileOf, phaseOf } from '../utils/opsActivity'

const nodeStatusKeys = {
  success: 'activity.node.done',
  error: 'activity.node.failed',
  queued: 'activity.node.queued',
  running_on_worker: 'activity.node.workerBusy',
  downloading: 'activity.node.downloading',
  // A backend upgrade only: the new build did not start and the previous one
  // is back, or the worker's reply never came.
  rolled_back: 'activity.node.rolledBack',
  unconfirmed: 'activity.node.unconfirmed',
}

// etaSeconds is derived by OperationsContext from the byte delta between
// polls. It is absent until two samples exist, and absent for every operation
// when it is absent for any byte-tracked one.
function formatEta(seconds) {
  if (!Number.isFinite(seconds) || seconds <= 0) return ''
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.round(seconds / 60)
  if (minutes < 60) return `${minutes} min`
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`
}

// `onReview` is the page's answer to an add-on install that stopped because the
// verified package asked for more host access than the administrator reviewed:
// the card then says "needs your review" and offers Review instead of Retry.
export default function OperationCard({ operation, onCancel, onPause, onResume, installRequest, onDismiss, onRetry, onReview, cancelling = false }) {
  // updates: the queued text is the one the Changes page shows for a queued row.
  const { t } = useTranslation(['operate', 'updates'])
  const nodes = Array.isArray(operation.nodes) ? operation.nodes : []
  // Holds only what the user chose. The default has to stay a live
  // expression: an operation appears in /api/operations as soon as it is
  // admitted, but its nodes are filled in later, when the fan-out starts
  // reporting. State seeded at mount would latch on the empty list.
  const [nodesOpenOverride, setNodesOpenOverride] = useState(null)
  const listId = useId()

  const failed = Boolean(operation.error)
  // What the server noted without failing the job, such as a GGUF scan finding:
  // shown whatever the state, so a flagged file is not missed while it installs.
  const warnings = Array.isArray(operation.warnings) ? operation.warnings : []
  const review = failed && isAddonInstallOp(operation) && needsApproval(operation)
  const name = operation.name || operation.id
  const kind = operation.isAddon ? t('activity.kind.addon') : operation.isBackend ? t('activity.kind.backend') : t('activity.kind.model')

  // Same chain as the one-line strip, so the two never describe one job
  // differently. Without it a removal and an install render identically: a
  // deletion has no phase, no bytes and no nodes to tell them apart.
  let icon
  let verb
  if (review) {
    icon = <Icon name="shield" className="operation-card__icon operation-card__icon--warn" />
    verb = t('activity.verb.needsReview')
  } else if (failed) {
    icon = <Icon name="alert-circle" className="operation-card__icon operation-card__icon--error" />
    // The failure phrase has to name the work that actually failed. A removal
    // or a staging job reported as a failed install describes the opposite of
    // what happened, and would make the missing Retry button look like a bug.
    if (operation.isDeletion) verb = t('activity.verb.failedRemoval', { kind })
    else if (operation.taskType === 'staging') verb = t('activity.verb.failedStaging')
    else if (operation.taskType === 'upgrade') verb = t('activity.verb.failedUpgrade', { kind })
    else if (operation.taskType === 'rollback') verb = t('activity.verb.failedRollback', { kind })
    else verb = t('activity.verb.failed', { kind })
  } else if (operation.paused) {
    icon = <Icon name="pause" className="operation-card__icon" />
    verb = t('activity.verb.paused')
  } else if (operation.isQueued) {
    icon = <Icon name="clock" className="operation-card__icon" />
    verb = t('row.queued', { ns: 'updates' })
  } else if (operation.taskType === 'staging') {
    icon = <Icon name="cloud-upload" className="operation-card__icon operation-card__icon--staging" />
    verb = t('activity.verb.staging')
  } else if (operation.taskType === 'upgrade') {
    icon = <span className="operation-card__spinner" aria-hidden="true" />
    verb = t('activity.verb.upgrading', { kind })
  } else if (operation.taskType === 'rollback') {
    icon = <span className="operation-card__spinner" aria-hidden="true" />
    verb = t('activity.verb.rollingBack', { kind })
  } else if (operation.isDeletion) {
    icon = <Icon name="trash" className="operation-card__icon operation-card__icon--removing" />
    verb = t('activity.verb.removing', { kind })
  } else {
    icon = <span className="operation-card__spinner" aria-hidden="true" />
    verb = t('activity.verb.installing', { kind })
  }

  const byteLabel = Number.isFinite(operation.currentBytes) && Number.isFinite(operation.totalBytes) && operation.totalBytes > 0
    ? `${formatBytes(operation.currentBytes)} / ${formatBytes(operation.totalBytes)}`
    : ''
  const phaseLabel = failed ? '' : phaseOf(operation, t)
  // For a model with several files, the file it is on ("File 2 of 3: x.gguf").
  // It replaces the raw server message, which names the same file by its path
  // on the server.
  const fileLabel = fileOf(operation, t)
  const etaLabel = formatEta(operation.etaSeconds)
  const rateLabel = Number.isFinite(operation.bytesPerSecond) && operation.bytesPerSecond > 0
    ? `${formatBytes(operation.bytesPerSecond)}/s`
    : ''
  // Same call the strip makes, for the same reason: a failed operation
  // stopped where it broke and a queued one has not moved, so neither has a
  // bar worth drawing.
  const showProgress = !failed && !operation.isQueued && operation.progress > 0
  // A queued one draws an empty bar, as the Changes page does: it is in line,
  // and only a running operation shows progress.
  const queued = !failed && Boolean(operation.isQueued)
  // A cancel waiting in its undo window takes the buttons away: pressing Cancel
  // twice would only end the window early.
  const canCancel = operation.cancellable && !failed && !cancelling
  // Only the server knows which operation can go on after a pause.
  const canPause = canCancel && Boolean(operation.pausable) && typeof onPause === 'function'
  const canResume = Boolean(operation.paused) && !cancelling && typeof onResume === 'function'
  const requesting = Boolean(installRequest && installRequest.jobID === operation.jobID)
  // Retrying means reconstructing an install call out of the operation, which
  // is page knowledge. The card offers the button only when the page handed it
  // a handler, so the control can never be present with nothing behind it.
  const canRetry = failed && !review && typeof onRetry === 'function'
  const canReview = review && typeof onReview === 'function'

  // One node needs no disclosure: the single row is the whole story, and a
  // count-less string would render "Show 1 nodes".
  const showNodesToggle = nodes.length > 1
  const nodesOpen = nodesOpenOverride ?? (nodes.length > 0 && nodes.length <= 4)
  const showNodesList = nodes.length > 0 && (nodesOpen || !showNodesToggle)

  return (
    <div
      className={`operation-card${failed && !review ? ' operation-card--error' : ''}${review ? ' operation-card--review' : ''}${cancelling ? ' operation-card--cancelling' : ''}`}
      data-testid="operation-card"
      data-job={operation.jobID}
      data-state={review ? 'review' : failed ? 'failed' : operation.paused ? 'paused' : operation.isQueued ? 'queued' : 'running'}
    >
      <div className="operation-card__main">
        {icon}

        <div className="operation-card__body">
          <div className="operation-card__title">
            <span className="operation-card__name">{name}</span>
            <span className="operation-card__tag">{kind}</span>
            {nodes.length > 1 && (
              <span className="operation-card__tag">{t('activity.nodeCount', { count: nodes.length })}</span>
            )}
          </div>

          <div className="operation-card__sub">
            <span className="operation-card__verb">{verb}</span>
            {operation.isAddon && operation.fromVersion && operation.toVersion && <span>{operation.fromVersion} to {operation.toVersion}</span>}
            {operation.nodeName && <span>{t('activity.toNode', { node: operation.nodeName })}</span>}
            {cancelling && <span>{t('activity.cancelling')}</span>}
            {review && <span className="operation-card__review" data-testid="operation-review-note">{t('activity.addonNeedsReview')}</span>}
            {failed && !review && <span className="operation-card__error" title={operation.error}>{operation.isAddon && operation.failureCode ? t(`activity.addonFailure.${operation.failureCode}`, { defaultValue: operation.error }) : operation.error}</span>}
            {warnings.map((line) => (
              <span key={line} className="operation-card__review" data-testid="operation-warning" role="status" title={line}>{line}</span>
            ))}
            {phaseLabel && <span>{phaseLabel}</span>}
            {/* Phases and byte counters exist only on the managed-artifact
                path, so a legacy files: gallery model and every backend
                install would otherwise say nothing beyond the verb. The
                server's own message is the only detail those jobs have. It is
                skipped while queued because there it is just "queued", which
                the line below already says in the user's language. */}
            {!failed && fileLabel && <span className="operation-card__message" data-testid="operation-file">{fileLabel}</span>}
            {!failed && !operation.isAddon && !phaseLabel && !fileLabel && !operation.isQueued && operation.message && (
              <span className="operation-card__message" title={operation.message}>{operation.message}</span>
            )}
            {!failed && byteLabel && (
              <span className="operation-card__bytes">
                {byteLabel}{rateLabel && ` · ${rateLabel}`}
              </span>
            )}
            {!failed && etaLabel && <span className="operation-card__bytes">{t('activity.timeLeft', { value: etaLabel })}</span>}
          </div>

          {(showProgress || queued) && (
            <div
              className="operation-card__track"
              role="progressbar"
              aria-valuenow={queued ? 0 : Math.round(operation.progress)}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-label={t('activity.progressLabel', { name })}
              data-queued={queued ? '' : undefined}
            >
              {showProgress && <span className="operation-card__fill" style={cssVars({ '--op-w': `${operation.progress}%` })} />}
            </div>
          )}
        </div>

        <div className="operation-card__actions">
          {showProgress && <span className="operation-card__pct" aria-hidden="true">{Math.round(operation.progress)}%</span>}
          {canPause && (
            <Button
              variant="ghost"
              size="sm"
              className="operation-card__pause"
              disabled={Boolean(installRequest)}
              busy={requesting && installRequest?.action === 'pause'}
              onClick={() => onPause(operation.jobID)}
              aria-label={t('activity.pauseLabel', { name })}
            >
              {t('activity.pause')}
            </Button>
          )}
          {canResume && (
            <Button size="sm" variant="secondary" icon="play" busy={requesting && installRequest?.action === 'resume'} disabled={Boolean(installRequest)} onClick={() => onResume(operation.jobID)} aria-label={t('activity.resumeLabel', { name })} data-testid="operation-resume">
              {t('activity.resume')}
            </Button>
          )}
          {canCancel && (
            // A page of cards would otherwise hand a screen reader a list of
            // identical "Cancel" buttons with nothing to tell them apart.
            <button
              type="button"
              className="dk-btn dk-btn--ghost dk-btn--sm operation-card__cancel"
              disabled={requesting}
              onClick={() => onCancel?.(operation.jobID)}
              aria-label={t('activity.cancelLabel', { name })}
            >
              {t('activity.cancel')}
            </button>
          )}
          {canRetry && (
            <button
              type="button"
              className="dk-btn dk-btn--secondary dk-btn--sm operation-card__retry"
              onClick={() => onRetry(operation)}
              aria-label={t('activity.retryLabel', { name })}
            >
              {t('activity.retry')}
            </button>
          )}
          {canReview && (
            <Button
              variant="secondary"
              size="sm"
              onClick={() => onReview(operation)}
              aria-label={t('activity.reviewLabel', { name })}
              data-testid="operation-review"
            >
              {t('activity.review')}
            </Button>
          )}
          {failed && (
            <button
              type="button"
              className="dk-btn dk-btn--ghost dk-btn--sm operation-card__hide"
              onClick={() => onDismiss?.(operation.jobID)}
              title={t('activity.moveToHistory')}
              aria-label={t('activity.dismissLabel', { name })}
            >
              {t('activity.dismiss')}
            </button>
          )}
        </div>
      </div>

      {/* The disclosure sits above what it discloses: a control that follows
          its own region reads backwards to anyone moving through the page. */}
      {showNodesToggle && (
        <button
          type="button"
          className="operation-card__nodes-toggle"
          aria-expanded={nodesOpen}
          aria-controls={listId}
          onClick={() => setNodesOpenOverride(!nodesOpen)}
        >
          <Icon name={`chevron-${nodesOpen ? 'up' : 'down'}`} />
          {nodesOpen ? t('activity.hideNodes') : t('activity.showNodes', { count: nodes.length })}
        </button>
      )}

      {/* Hidden rather than unmounted while collapsed, so the toggle's
          aria-controls always points at something that exists. */}
      {nodes.length > 0 && (
        <ul className="operation-nodes-list" id={listId} hidden={!showNodesList}>
          {nodes.map((node) => (
            <li key={node.node_id} className={`operation-node operation-node-${node.status}`}>
              <span className={`operation-node-status operation-node-status-${node.status}`}>
                {/* An unmapped status is shown as it arrived: inventing
                    "queued" for it would report a state the node is not in. */}
                {nodeStatusKeys[node.status] ? t(nodeStatusKeys[node.status]) : node.status}
              </span>
              <span className="operation-node-name">{node.node_name || node.node_id}</span>
              {node.file_name && (
                <span className="operation-node-file" title={node.file_name}>{node.file_name}</span>
              )}
              {(node.current || node.total) && (
                <span className="operation-node-bytes">{node.current || '?'} / {node.total || '?'}</span>
              )}
              {node.percentage > 0 && (
                <span className="operation-node-pct">{Math.round(node.percentage)}%</span>
              )}
              {node.error && (
                <span className="operation-node-error" title={node.error}>{node.error}</span>
              )}
              {node.percentage > 0 && node.percentage < 100 && (
                <div className="operation-node-bar-container">
                  <div className="operation-node-bar" style={cssVars({ '--op-w': `${node.percentage}%` })} />
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
