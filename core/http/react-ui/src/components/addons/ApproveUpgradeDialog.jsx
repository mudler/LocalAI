/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import './host-access.css'
import { AppIcon } from './AddonBits'
import { hostGrantsApi } from '../../utils/addonsClient'
import { approvalRequest } from './approvalRequest'
import { UntrustedNotice } from './AddonBits'
import { signedBy } from './addonState'
import AddonOpStatus from './AddonOpStatus'
import CredentialHosts from './CredentialHosts'
import HostAccessList, { UnavailableOps } from './HostAccessList'
import HostDialog from './HostDialog'
import UnsignedTick from './UnsignedTick'
import { useHostPreview } from './useHostPreview'
import { approvalBody, approvalStage, installBlock, installBlockWords } from './hostGrantsState'
import { describeError, lockWords } from './errors'
import { upgradeFailureWords } from './updateReview'

// The approval of an upgrade that asks for more than the old version holds. The
// old version keeps running until the administrator approves here. Only the
// operations that are new are highlighted; the rest is context.
export default function ApproveUpgradeDialog({ addon, sourceId, upgrade, onClose, onDone }) {
  const { t } = useTranslation('addons')
  const entry = { sourceId: sourceId || addon.sourceId, id: addon.id, version: addon.pendingUpgrade.version }
  const host = useHostPreview(entry)
  const [sending, setSending] = useState(false)
  const [failure, setFailure] = useState(null)
  // The approval runs as the operation of the add-on in the upgrade store, not
  // in this dialog: closing the dialog leaves it running, and opening it again
  // shows it queued or running, with Cancel, and sends nothing a second time.
  const op = upgrade.opOf(addon.id)
  const failedOp = op && op.state === 'failed' ? op : null
  const running = sending || Boolean(op && !failedOp)
  const busy = running
  const ready = host.status === 'ready'
  const block = ready ? installBlock(host.preview) : null
  const added = ready ? (host.preview.added.length > 0 ? host.preview.added : addon.pendingUpgrade.delta) : addon.pendingUpgrade.delta
  // The tick holds for one preview: a new review starts unticked.
  const [ackedFor, setAckedFor] = useState('')
  const needsAck = ready && host.preview.acknowledgeUnsignedRequired
  const acked = needsAck && ackedFor === host.preview.nonce
  const approve = async () => {
    setSending(true); setFailure(null)
    const body = approvalBody(host.preview, host.ticked, { action: 'upgrade', sourceId: entry.sourceId, addonId: addon.id, version: entry.version, acknowledgeUnsigned: acked })
    const out = await upgrade.approve(addon, approvalRequest(addon, body, hostGrantsApi.queue))
    setSending(false)
    if (out && out.ok) { onDone?.(addon); return }
    if (out && out.message && out.outcome !== 'cancelled' && out.outcome !== 'detached') setFailure(upgradeFailureWords(out.message, t))
  }
  const note = upgrade.noteOf(addon.id)
  return (
    <HostDialog
      testId="approve-dialog"
      busy={busy}
      dismissWhenBusy
      closeLabel={t('catalog.close')}
      title={t('hostAccess.approve.title', { name: addon.title, version: entry.version })}
      onClose={onClose}
      actions={(
        <>
          <Button onClick={onClose} data-testid="approve-dismiss">{running ? t('catalog.close') : t('catalog.cancel')}</Button>
          <Button variant="primary" busy={busy} disabled={!ready || busy || Boolean(block) || (needsAck && !acked)} onClick={approve} data-autofocus="true" data-testid="approve-confirm">{t('hostAccess.approve.action')}</Button>
        </>
      )}
    >
      <div className="ha-who">
        <AppIcon src={`/api/addons/apps/${encodeURIComponent(addon.id)}/icon`} id={addon.id} name={addon.title} size={40} />
        <p className="ha-who__text">{t('hostAccess.approve.body', { name: addon.title, current: addon.version })}</p>
      </div>
      {running && <Callout tone="info" role="status" testId="approve-running">{t('hostAccess.approve.running')}</Callout>}
      {op && !failedOp && <AddonOpStatus op={op} name={addon.title} version={addon.version} onCancel={upgrade.cancel} />}
      {!op && note && <AddonOpStatus note={note} name={addon.title} version={addon.version} onDismissNote={upgrade.closeNote} />}
      {host.status === 'loading' && <p className="ha-empty" role="status" data-testid="approve-loading">{t(host.slow ? 'hostAccess.loadingSlow' : 'hostAccess.loading')}</p>}
      {host.status === 'error' && (
        <Callout tone="error" role="alert" testId="approve-preview-error" actions={<Button size="sm" icon="refresh" onClick={host.retry}>{t('catalog.retry')}</Button>}>
          {describeError(host.error, t)}
        </Callout>
      )}
      {ready && host.preview.official !== true && <UntrustedNotice library={entry.sourceId} signer={signedBy(null, host.preview)} testId="approve-untrusted-source" />}
      {ready && <HostAccessList ops={host.preview.ops} ticked={host.ticked} onTick={host.setTick} added={added} testId="approve" locked={host.preview.locked} />}
      {ready && <UnavailableOps items={host.preview.unavailable} testId="approve" />}
      {ready && <CredentialHosts hosts={host.preview.credentialHosts} testId="approve-credential-hosts" />}
      {needsAck && (
        <Callout tone="warn" testId="approve-unsigned-control">
          {t('file.unsignedControlNotice')}
          {!host.preview.locked && <UnsignedTick checked={acked} onChange={(on) => setAckedFor(on ? host.preview.nonce : '')} testId="approve-unsigned-ack" />}
        </Callout>
      )}
      {ready && host.preview.locked && <Callout tone="info" testId="approve-locked">{lockWords(host.preview.lockedReason, t)}</Callout>}
      {block && <Callout tone="error" role="alert" testId="approve-blocked">{installBlockWords(block, t)}</Callout>}
      {failedOp && !running && <Callout tone="error" role="alert" testId="approve-failed">{upgradeFailureWords(failedOp.errorKey, t)}</Callout>}
      {!failedOp && failure && <Callout tone="error" role="alert" testId="approve-failed">{failure}</Callout>}
    </HostDialog>
  )
}

// The banner of an upgrade the host holds, in the state the approval is in:
// waiting for the administrator (the old version keeps running, with the
// button that opens the review), queued or running after the approval (no
// button, the state and Cancel), being canceled, or failed (the failure and a
// new review). `full` (a page with no row of the add-on to show it) adds the
// note of a canceled one.
export function WaitingBanner({ addon, onReview, busy = false, op = null, note = null, full = false, upgrade = null }) {
  const { t } = useTranslation('addons')
  const stage = approvalStage(op)
  const version = addon.pendingUpgrade.version
  const names = { name: addon.title, version }
  const review = (label) => (
    <Button size="sm" variant={label === t('hostAccess.waiting.review') ? 'primary' : 'secondary'} disabled={busy} onClick={onReview} aria-label={t('hostAccess.waiting.reviewNamed', { name: addon.title })} data-testid="host-waiting-review">{label}</Button>
  )
  if (stage === 'queued' || stage === 'running') {
    return (
      <Callout tone="info" icon="refresh" title={t('hostAccess.waiting.updatingTitle', names)} testId="host-waiting" data-stage={stage} data-app={addon.id}>
        {stage === 'queued' && <p className="ao-entry__note" role="status" data-testid="host-waiting-progress">{t('hostAccess.waiting.queuedBody')}</p>}
        <AddonOpStatus op={op} name={addon.title} version={addon.version} onCancel={upgrade ? upgrade.cancel : undefined} />
      </Callout>
    )
  }
  if (stage === 'cancelling') {
    return (
      <Callout tone="info" icon="refresh" title={t('hostAccess.waiting.cancellingTitle', names)} testId="host-waiting" data-stage={stage} data-app={addon.id}>
        <AddonOpStatus op={op} name={addon.title} version={addon.version} />
      </Callout>
    )
  }
  if (stage === 'failed') {
    return (
      <Callout
        tone="error"
        title={t('hostAccess.waiting.failedTitle', names)}
        testId="host-waiting"
        data-stage={stage}
        data-app={addon.id}
        actions={review(t('hostAccess.waiting.reviewAgain'))}
      >
        <p className="ao-entry__note" data-tone="error" role="alert" data-testid="host-waiting-failed">{upgradeFailureWords(op.errorKey, t)}</p>
      </Callout>
    )
  }
  return (
    <Callout
      tone="warn"
      icon="shield"
      title={t('hostAccess.waiting.title', names)}
      testId="host-waiting"
      data-stage={stage}
      data-app={addon.id}
      actions={review(t('hostAccess.waiting.review'))}
    >
      {t('hostAccess.waiting.body', { current: addon.version, count: addon.pendingUpgrade.delta.length })}
      {addon.pendingUpgrade.delta.length > 0 && (
        <span className="ha-adds" data-testid="host-waiting-adds">
          <span className="ha-adds__label">{t('hostAccess.waiting.adds')}</span>
          {addon.pendingUpgrade.delta.map(n => <code key={n} className="ha-adds__op">{n}</code>)}
        </span>
      )}
      {full && upgrade && note && <AddonOpStatus note={note} name={addon.title} version={addon.version} onDismissNote={upgrade.closeNote} />}
    </Callout>
  )
}
