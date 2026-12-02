import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { addonsApi } from '../../utils/addonsClient'
import { approvalState } from '../../addons/approval'
import { waitingRows } from '../../utils/waitingChanges'
import { useAddonTitle } from '../../addons/useAddonRegistry'
import { PROPOSAL_SETTLED } from '../../utils/proposalSettled'
// eslint-disable-next-line no-unused-vars -- used as JSX below
import { ReviewChange } from '../chat/ChangeNote'

// The changes of add-ons that wait for the person: a write on a connection that
// asks first, or a tool that always asks. The model of a chat tells the person
// to confirm them in the chat or here; this is the place that lists every one
// of them (GET /api/addons/proposals?state=pending, the person's own), with the
// same Review and confirm button that opens the host approval of each. A
// decided one leaves the list. Nothing is drawn while none waits.
export default function WaitingChanges({ api = addonsApi }) {
  const { t } = useTranslation('addons')
  const { t: tc } = useTranslation('chats')
  const [rows, setRows] = useState([])
  const [tick, setTick] = useState(0)
  useEffect(() => {
    const ctl = new AbortController()
    api.call('/api/addons/proposals?state=pending', { signal: ctl.signal })
      .then(list => setRows(waitingRows(list)))
      .catch(() => { if (!ctl.signal.aborted) setRows([]) })
    return () => ctl.abort()
  }, [api, tick])
  useEffect(() => {
    const on = () => setTick(n => n + 1)
    globalThis.addEventListener?.(PROPOSAL_SETTLED, on)
    return () => globalThis.removeEventListener?.(PROPOSAL_SETTLED, on)
  }, [])
  if (rows.length === 0) return null
  return (
    <section className="ao-waiting" data-testid="addons-waiting" aria-labelledby="ao-waiting-title">
      <h2 id="ao-waiting-title" className="ao-waiting__title">{t('waiting.title', { count: rows.length })}</h2>
      <p className="ao-waiting__supporting">{t('waiting.supporting')}</p>
      <ul className="ao-waiting__list">
        {rows.map(p => <WaitingRow key={p.id} proposal={p} t={t} tc={tc} />)}
      </ul>
    </section>
  )
}

// eslint-disable-next-line no-unused-vars -- used as JSX above
function WaitingRow({ proposal, t, tc }) {
  const { i18n } = useTranslation()
  const title = useAddonTitle(proposal.addonId) || proposal.addonId
  const state = approvalState(proposal)
  const facts = [
    proposal.connectionName ? t('waiting.connection', { name: proposal.connectionName }) : '',
    state.tool,
    state.expiresAt ? t('waiting.expires', { time: new Date(state.expiresAt).toLocaleTimeString(i18n.language) }) : '',
  ].filter(Boolean)
  return (
    <li className="ao-waiting__row" data-testid="addons-waiting-row" data-proposal={proposal.id}>
      <span className="ao-waiting__what">
        <span className="ao-waiting__addon">{title}</span>
        {facts.length > 0 && <span className="ao-waiting__facts">{facts.join(' · ')}</span>}
      </span>
      <span className="ao-waiting__action">
        <ReviewChange change={{ addonId: proposal.addonId, proposalId: proposal.id }} t={tc} />
      </span>
    </li>
  )
}
