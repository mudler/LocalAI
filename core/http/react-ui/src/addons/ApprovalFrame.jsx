/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { addonsApi } from '../utils/addonsClient'
import { RegistryContext } from './registryContext'
import { localizedText } from '../components/addons/addonState'
import { approvalState, cancelCall, confirmCall, rendererProps } from './approval'
import { announceProposalSettled } from '../utils/proposalSettled'
import { rendererFor, resultText } from './slots'
import SlotBoundary from './SlotBoundary'

// The host's frame around an add-on proposal. It loads the stored proposal
// from the server and draws the facts the host knows (who, how many changes,
// when it expires, the state). The add-on's approval-card component, when the
// manifest declares one for the tool, draws the details inside the body.
//
// Confirm and Cancel belong to the frame. The card gets plain data: no
// callback, no digest, nothing that could decide. A confirmation names the
// proposal in X-LocalAI-Confirm and carries the digest that was displayed; the
// server accepts it only from the proposer's own browser session.
//
// When the person's own click settles the proposal (applied or cancelled), the
// frame stops drawing the card and the facts, says the outcome in one line and
// closes by itself after a short moment; the person can close it at once. A
// proposal that was already settled when the frame opened stays as it was
// read, so the person can look at the outcome.
export const DONE_CLOSE_MS = 2500
const DONE_STATES = ['applied', 'cancelled']

export default function ApprovalFrame({ addonId, proposalId, onClose }) {
  const { t, i18n } = useTranslation('addons')
  const registry = useContext(RegistryContext)
  const [proposal, setProposal] = useState(null)
  const [phase, setPhase] = useState('loading')
  const [busy, setBusy] = useState(false)
  const [now, setNow] = useState(() => Date.now())
  // The outcome of a decision made in this frame, or '' while none was made.
  const [done, setDone] = useState('')

  useEffect(() => {
    setDone('')
    const controller = new AbortController()
    setPhase('loading')
    addonsApi.call(`/api/addons/proposals/${encodeURIComponent(proposalId)}`, { signal: controller.signal })
      .then((p) => {
        // A proposal of another add-on is never shown in this add-on's frame.
        if (!p || p.addonId !== addonId) { setPhase('failed'); return }
        setProposal(p)
        setPhase('ready')
      })
      .catch((e) => { if (!(e && e.name === 'AbortError')) setPhase('failed') })
    return () => controller.abort()
  }, [addonId, proposalId])

  const state = useMemo(() => approvalState(proposal, now), [proposal, now])
  useEffect(() => {
    if (!state.expiresAt || state.expired) return undefined
    const timer = setTimeout(() => setNow(Date.now()), Math.max(250, state.expiresAt - Date.now() + 50))
    return () => clearTimeout(timer)
  }, [state.expiresAt, state.expired])

  // The frame closes itself a moment after the person's decision, so a
  // finished approval does not stay on screen with the card of a change that
  // already happened.
  // The close function may change with every render of the dialog, so the
  // timer reads the latest one and is not restarted by it.
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const canClose = Boolean(onClose)
  useEffect(() => {
    if (!done || !canClose) return undefined
    const timer = setTimeout(() => closeRef.current?.(), DONE_CLOSE_MS)
    return () => clearTimeout(timer)
  }, [done, canClose])

  const send = useCallback(async (call) => {
    if (!call || busy) return
    setBusy(true)
    try {
      const next = await addonsApi.call(call.path, { method: call.method, headers: call.headers, body: call.body })
      if (next && next.id === proposalId) {
        setProposal(next)
        announceProposalSettled(next)
        if (DONE_STATES.includes(next.state)) setDone(next.state)
      }
      setPhase('ready')
    } catch {
      setPhase('rejected')
    } finally {
      setBusy(false)
    }
  }, [busy, proposalId])

  const app = registry ? registry.apps.find(a => a.id === addonId) : null
  const instance = registry ? registry.instances.find(i => i.id === addonId) : null
  const Card = app && instance ? rendererFor(app, instance, 'approval-card', state.tool) : null
  const title = localizedText(app, 'title', i18n.language) || addonId
  const stateKey = ['pending', 'applied', 'cancelled', 'expired', 'executing', 'rejected', 'outcome-unknown', 'abandoned-unknown'].includes(state.state)
    ? state.state : 'unknown'

  return (
    <div className="ao-approval" data-testid="approval-frame" data-state={state.state || phase}>
      <p className="ao-approval__from">{t('approval.from', { addon: title })}</p>
      {proposal && proposal.connectionName && (
        // Which connection the change will be made with, taken from the stored
        // proposal and shown before the person confirms.
        <p className="ao-approval__connection" data-testid="approval-connection">{t('approval.connection', { name: proposal.connectionName })}</p>
      )}
      {phase === 'loading' && <p role="status">{t('approval.loading')}</p>}
      {phase === 'failed' && <p role="alert">{t('approval.failed')}</p>}
      {phase === 'rejected' && <p role="alert">{t('approval.rejected')}</p>}
      {proposal && done && (
        <>
          <p className="ao-approval__done" role="status" data-testid="approval-done" data-outcome={done}>{t(`approval.done.${done}`)}</p>
          {onClose && (
            <div className="ao-approval__foot">
              <button type="button" className="dk-btn dk-btn--secondary" data-testid="approval-done-close" onClick={onClose}>{t('approval.close')}</button>
            </div>
          )}
        </>
      )}
      {proposal && !done && (
        <>
          <dl className="ao-approval__facts">
            <div><dt>{t('approval.changes')}</dt><dd data-testid="approval-count">{state.count}</dd></div>
            {state.expiresAt && <div><dt>{t('approval.expires')}</dt><dd>{new Date(state.expiresAt).toLocaleTimeString(i18n.language)}</dd></div>}
            <div><dt>{t('approval.state')}</dt><dd data-testid="approval-state">{t(`approval.states.${stateKey}`)}</dd></div>
          </dl>
          <div className="ao-approval__body" data-addon={addonId} data-testid="approval-body">
            {Card ? (
              <SlotBoundary label={t('slots.unavailable')}>
                <Card {...rendererProps(proposal)} />
              </SlotBoundary>
            ) : (
              <pre className="ao-result" data-testid="approval-generic">{resultText(proposal.effects && proposal.effects.sample)}</pre>
            )}
          </div>
          {state.expired && state.state === 'pending' && <p role="status">{t('approval.expired')}</p>}
          <div className="ao-approval__foot">
            <button type="button" className="dk-btn dk-btn--secondary" disabled={busy || !state.canDecide} data-testid="approval-cancel"
              onClick={() => send(cancelCall(proposal))}>{t('approval.cancel')}</button>
            <button type="button" className="dk-btn dk-btn--primary" disabled={busy || !state.canDecide} data-testid="approval-confirm"
              onClick={() => send(confirmCall(proposal))}>{t('approval.confirm')}</button>
          </div>
        </>
      )}
      {onClose && !proposal && (
        <div className="ao-approval__foot">
          <button type="button" className="dk-btn dk-btn--secondary" onClick={onClose}>{t('approval.close')}</button>
        </div>
      )}
    </div>
  )
}
