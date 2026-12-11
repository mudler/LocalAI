/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import './host-access.css'
import { hostGrantsApi } from '../../utils/addonsClient'
import { UntrustedNotice } from './AddonBits'
import { signedBy } from './addonState'
import CredentialHosts from './CredentialHosts'
import HostAccessList, { UnavailableOps } from './HostAccessList'
import HostDialog from './HostDialog'
import UnsignedTick from './UnsignedTick'
import { useHostPreview } from './useHostPreview'
import { approvalBody, installBlock, installBlockWords } from './hostGrantsState'
import { describeError, describeOutcome, lockWords } from './errors'

// The move of an add-on installed from an unsigned file to a library, with its
// data. It is the one way the data changes publisher, so it names both origins
// and needs a tick of its own. The server takes it only from this page, bound
// to the packages this dialog shows.
export default function MoveSourceDialog({ addon, title, target, actions, api, onClose, onDone }) {
  const { t } = useTranslation('addons')
  const host = useHostPreview({ sourceId: target.sourceId, id: addon.id, version: target.selection, move: true })
  const ready = host.status === 'ready' && Boolean(host.preview.move)
  const preview = ready ? host.preview : null
  const key = `move:${addon.id}:${addon.generation}`
  const state = actions.state[key]
  const running = state?.phase === 'working'
  // The tick and an outcome hold for one preview: a new review starts clean.
  const [confirmedFor, setConfirmedFor] = useState('')
  const [ackedFor, setAckedFor] = useState('')
  const [sentFor, setSentFor] = useState('')
  const confirmed = ready && confirmedFor === preview.nonce
  const needsAck = ready && preview.acknowledgeUnsignedRequired
  const acked = needsAck && ackedFor === preview.nonce
  const block = ready ? installBlock(preview) : null
  const failed = ready && sentFor === preview.nonce && state?.outcome && state.outcome !== 'completed'
  // A package that did not start is answered as a plain 403 (addon_error), which
  // is not a matter of permission: say what became of the version and its data.
  const rolledBack = failed && ((state.outcome === 'failed' && !state.error?.type) || (state.outcome === 'denied' && state.error?.type === 'addon_error'))
  const names = { name: title, library: target.sourceName }

  const move = async () => {
    setSentFor(preview.nonce)
    const body = approvalBody(preview, host.ticked, {
      action: preview.installed ? 'upgrade' : 'install', sourceId: target.sourceId, addonId: addon.id, version: target.selection, acknowledgeUnsigned: acked,
    })
    const out = await actions.run(key, {
      addonId: addon.id,
      submit: (operationId, signal) => hostGrantsApi.install({ ...body, operationId, move: { previousReceipt: preview.move.previousReceipt, confirm: true } }, signal),
      verify: async (signal) => (await api.installed(signal)).some(a => a.id === addon.id && a.sourceId === target.sourceId),
    })
    if (out?.outcome === 'completed') onDone()
  }
  const again = () => { actions.clear(key); setSentFor(''); host.retry() }

  return (
    <HostDialog
      testId="move-dialog"
      busy={running}
      dismissWhenBusy
      closeLabel={t('catalog.close')}
      title={t('move.title', names)}
      onClose={onClose}
      actions={(
        <>
          <Button onClick={onClose} data-testid="move-dismiss">{running ? t('catalog.close') : t('catalog.cancel')}</Button>
          <Button variant="primary" busy={running} disabled={!confirmed || running || Boolean(failed) || Boolean(block) || (needsAck && !acked)} onClick={move} data-testid="move-confirm">{t('move.confirmAction')}</Button>
        </>
      )}
    >
      {host.status === 'loading' && <p className="ha-empty" role="status" data-testid="move-loading">{t(host.slow ? 'hostAccess.loadingSlow' : 'hostAccess.loading')}</p>}
      {host.status === 'error' && (
        <Callout tone="error" role="alert" testId="move-preview-error" actions={<Button size="sm" icon="refresh" onClick={host.retry}>{t('catalog.retry')}</Button>}>
          {describeError(host.error, t)}
        </Callout>
      )}
      {ready && (
        <>
          <dl className="dk-kv ao-kv" data-testid="move-origins">
            <dt>{t('move.from')}</dt><dd data-testid="move-from">{t('move.fromValue', { origin: t('file.sourceValue'), version: preview.move.fromVersion })}</dd>
            <dt>{t('move.to')}</dt><dd data-testid="move-to">{t('move.toValue', { library: preview.move.toSourceName || target.sourceId, version: preview.version })}</dd>
            {preview.signer && <><dt>{t('move.signer')}</dt><dd data-testid="move-signer">{preview.signer}</dd></>}
          </dl>
          <Callout tone="warn" testId="move-warning">{t('move.warning', names)}</Callout>
          <p>{t('move.keeps')} {t('move.oneWay')}</p>
          {preview.official !== true && <UntrustedNotice library={target.sourceName} signer={signedBy(null, preview)} testId="move-untrusted-source" />}
          <HostAccessList ops={preview.ops} ticked={host.ticked} onTick={host.setTick} added={preview.added} testId="move" locked={preview.locked} />
          <UnavailableOps items={preview.unavailable} testId="move" />
          <CredentialHosts hosts={preview.credentialHosts} testId="move-credential-hosts" />
          {needsAck && (
            <Callout tone="warn" testId="move-unsigned-control">
              {t('file.unsignedControlNotice')}
              {!preview.locked && <UnsignedTick checked={acked} onChange={(on) => setAckedFor(on ? preview.nonce : '')} testId="move-unsigned-ack" />}
            </Callout>
          )}
          {preview.locked && <Callout tone="info" testId="move-locked">{lockWords(preview.lockedReason, t)}</Callout>}
          {block && <Callout tone="error" role="alert" testId="move-blocked">{installBlockWords(block, t)}</Callout>}
          <p>
            <label>
              <input type="checkbox" className="dk-check" checked={confirmed} disabled={running} onChange={(e) => setConfirmedFor(e.target.checked ? preview.nonce : '')} data-testid="move-ack" />
              {' '}{t('move.confirm', names)}
            </label>
          </p>
        </>
      )}
      {running && <Callout tone="info" role="status" testId="move-running">{t('move.running')}</Callout>}
      {failed && (
        <Callout tone="error" role="alert" testId="move-failed" actions={<Button size="sm" icon="refresh" onClick={again}>{t('move.reviewAgain')}</Button>}>
          {rolledBack ? t('move.failed') : describeOutcome(state.outcome, t, state.error)}
        </Callout>
      )}
    </HostDialog>
  )
}
