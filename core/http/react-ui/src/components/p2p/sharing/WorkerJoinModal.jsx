/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../../Dialog'
import { Button, Callout, StatusChip } from '../../ui'
import { p2pSharesApi } from '../../../utils/api'
import { leaseSummary } from '../../../utils/sharing'
import './sharing.css'

// The lender's approval of a worker join: a paired instance asks to use this
// machine as a worker. The lender sees what the machine offers, sets the caps
// for this borrower, and approves, refuses, or (for a lease in use) ends it.
export default function WorkerJoinModal({ lease, peerName, onClose, onDone }) {
  const { t } = useTranslation('p2p')
  const uid = useId()
  const [caps, setCaps] = useState({
    max_vram_gb: lease.caps?.max_vram_gb || '',
    max_parallel: lease.caps?.max_parallel || '',
  })
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const pending = lease.state === 'pending'
  const peer = peerName || lease.borrower
  const num = v => (String(v).trim() === '' ? 0 : Math.max(0, Math.floor(Number(v)) || 0))

  const decide = async (decision) => {
    setBusy(decision); setError('')
    try {
      await p2pSharesApi.decideLease(lease.id, decision, decision === 'approve' ? { max_vram_gb: num(caps.max_vram_gb), max_parallel: num(caps.max_parallel) } : undefined)
      onDone(decision, peer)
    } catch (err) {
      setError(t('sharing.join.failed', { message: err?.message || '' }))
      setBusy('')
    }
  }

  return (
    <Dialog
      title={t('sharing.join.title', { peer })} onClose={onClose} pending={Boolean(busy)} closeLabel={t('sharing.modal.close')}
      labelId={`${uid}-title`} testId="sharing-join-modal"
      foot={pending ? (
        <>
          <Button onClick={onClose} disabled={Boolean(busy)}>{t('sharing.join.later')}</Button>
          <Button variant="danger-ghost" busy={busy === 'deny'} disabled={Boolean(busy)} onClick={() => decide('deny')} data-testid="sharing-join-deny">{t('sharing.join.deny')}</Button>
          <Button variant="primary" busy={busy === 'approve'} disabled={Boolean(busy)} onClick={() => decide('approve')} data-testid="sharing-join-approve">{t('sharing.join.approve')}</Button>
        </>
      ) : (
        <>
          <Button onClick={onClose} disabled={Boolean(busy)}>{t('sharing.modal.close')}</Button>
          <Button variant="danger" busy={busy === 'revoke'} disabled={Boolean(busy)} onClick={() => decide('revoke')} data-testid="sharing-join-revoke">{t('sharing.join.revoke')}</Button>
        </>
      )}
    >
      <div className="sharing-form">
        <p>{t('sharing.join.body', { peer })}</p>
        <div className="sharing-field">
          <span className="dk-label">{t('sharing.join.resources')}</span>
          <ul className="sharing-facts" data-testid="sharing-join-resources">
            {leaseSummary(lease).map(r => <li key={r.key}>{t(`sharing.join.${r.key}`, { count: r.value })}</li>)}
          </ul>
        </div>
        {pending ? (
          <fieldset className="sharing-field">
            <legend className="dk-label">{t('sharing.join.caps')}</legend>
            <div className="sharing-caps">
              <label className="sharing-cap">
                <span className="dk-label">{t('sharing.modal.maxVram')}</span>
                <input className="dk-input" type="number" min="0" inputMode="numeric" value={caps.max_vram_gb}
                  onChange={e => setCaps({ ...caps, max_vram_gb: e.target.value })} data-testid="sharing-join-vram" />
              </label>
              <label className="sharing-cap">
                <span className="dk-label">{t('sharing.modal.maxParallel')}</span>
                <input className="dk-input" type="number" min="0" inputMode="numeric" value={caps.max_parallel}
                  onChange={e => setCaps({ ...caps, max_parallel: e.target.value })} data-testid="sharing-join-parallel" />
              </label>
            </div>
            <p className="dk-hint">{t('sharing.modal.capsHint')}</p>
          </fieldset>
        ) : (
          <StatusChip tone="ok" dot>{t('sharing.join.active', { peer })}</StatusChip>
        )}
        {error && <Callout tone="error" role="alert" testId="sharing-join-error">{error}</Callout>}
      </div>
    </Dialog>
  )
}
