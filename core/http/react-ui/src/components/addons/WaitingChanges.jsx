import { useTranslation } from 'react-i18next'
import { addonsApi } from '../../utils/addonsClient'
import { approvalState } from '../../addons/approval'
import { useWaitingAddonChanges } from '../../hooks/useWaitingAddonChanges'
import { useAddonTitle } from '../../addons/useAddonRegistry'
// eslint-disable-next-line no-unused-vars -- used as JSX below
import { ReviewChange } from '../chat/ChangeNote'

// The changes of add-ons that wait for the person: a write on a connection that
// asks first, or a tool that always asks. The model of a chat tells the person
// to confirm them in the chat or here; this is the place that lists every one
// of them (GET /api/addons/proposals?state=pending, the person's own), with the
// same Review and confirm button that opens the host approval of each. A
// decided or expired one leaves the list; the list stays fresh by the rules of
// the inbox (hooks/useWaitingAddonChanges.js), which lists the same changes.
// Nothing is drawn while none waits.
export default function WaitingChanges({ api = addonsApi }) {
  const { t } = useTranslation('addons')
  const { t: tc } = useTranslation('chats')
  const { rows } = useWaitingAddonChanges({ api })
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

// One waiting change: the add-on, the connection, the tool and when it runs
// out, with the Review and confirm button. The inbox panel draws the same row
// under its own class names (cls) and test id.
export function WaitingRow({ proposal, t, tc, cls = 'ao-waiting', testId = 'addons-waiting-row' }) {
  const { i18n } = useTranslation()
  const title = useAddonTitle(proposal.addonId) || proposal.addonId
  const state = approvalState(proposal)
  const facts = [
    proposal.connectionName ? t('waiting.connection', { name: proposal.connectionName }) : '',
    state.tool,
    state.expiresAt ? t('waiting.expires', { time: new Date(state.expiresAt).toLocaleTimeString(i18n.language) }) : '',
  ].filter(Boolean)
  return (
    <li className={`${cls}__row`} data-testid={testId} data-proposal={proposal.id}>
      <span className={`${cls}__what`}>
        <span className={`${cls}__addon`}>{title}</span>
        {facts.length > 0 && <span className={`${cls}__facts`}>{facts.join(' · ')}</span>}
      </span>
      <span className={`${cls}__action`}>
        <ReviewChange change={{ addonId: proposal.addonId, proposalId: proposal.id }} t={tc} />
      </span>
    </li>
  )
}
