/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { chatApprovalsApi } from '../../utils/api'
import { editedOf, fieldsOf, titleOf } from '../../utils/approvals'
import { relativeDate } from '../../utils/fileBrowser'
import Icon from '../Icon'
import { Button, Callout } from '../ui'
import './approvals.css'

// One request: what waits, for whom, and the answer. Inputs show when the run
// keeps its details; they are a form when the step lets the approver edit.
function ApprovalCard({ a, t, locale, onAnswered }) {
  const id = useId()
  const [fields, setFields] = useState(() => fieldsOf(a.inputs))
  const [editing, setEditing] = useState(false)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const until = a.expires ? relativeDate(a.expires, { locale }) : null

  const answer = async (approve) => {
    setError('')
    let edited
    if (approve && editing) {
      const out = editedOf(fields, a.inputs)
      if (out.error) { setError(t('inbox.approvals.badJson', { field: out.error })); return }
      edited = out.edited
    }
    setBusy(approve ? 'approve' : 'reject')
    try {
      if (approve) await chatApprovalsApi.approve(a.id, edited)
      else await chatApprovalsApi.reject(a.id)
      onAnswered(a.id, approve ? 'approved' : 'rejected')
    } catch (e) {
      if (e?.status === 409) onAnswered(a.id, 'closed')
      else setError(e?.message || t('errors.send'))
    } finally {
      setBusy('')
    }
  }
  const setText = (key, text) => setFields(fs => fs.map(f => (f.key === key ? { ...f, text } : f)))

  return (
    <li className="nx-ask" data-testid="inbox-approval" aria-labelledby={`${id}-t`}>
      <span className="nx-tile nx-tile--warn" aria-hidden="true"><Icon name={a.kind === 'agent_call' ? 'robot' : 'bolt'} /></span>
      <div className="nx-ask__text">
        <span id={`${id}-t`} className="nx-item__title">
          {a.kind === 'agent_call'
            ? t('inbox.approvals.callTitle', { workflow: a.workflow_name, tool: titleOf(a) })
            : t('inbox.approvals.stepTitle', { workflow: a.workflow_name, step: titleOf(a) })}
        </span>
        {a.message && <span className="nx-item__body">{a.message}</span>}
        <span className="nx-item__meta">
          {a.owner_name && <span>{t('inbox.approvals.ofOwner', { name: a.owner_name })}</span>}
          {until && <span title={until.exact}>{t('inbox.approvals.until', { when: until.label })}</span>}
        </span>
        {fields.length > 0 && !editing && (
          <dl className="nx-ask__inputs" data-testid="inbox-approval-inputs">
            {fields.map(f => (
              <div key={f.key} className="nx-ask__input">
                <dt>{f.key}</dt>
                {/* tabIndex: a value longer than its box scrolls with the keyboard too */}
                <dd tabIndex={0} aria-label={f.key}>{f.text}</dd>
              </div>
            ))}
          </dl>
        )}
        {editing && (
          <div className="nx-ask__form">
            {fields.map(f => (
              <label key={f.key} className="nx-ask__field">
                <span className="dk-label">{f.key}</span>
                <textarea
                  className="dk-textarea nx-ask__area" rows={Math.min(6, f.text.split('\n').length + 1)} spellCheck={!f.json} value={f.text}
                  onChange={(e) => setText(f.key, e.target.value)} data-testid={`inbox-approval-field-${f.key}`}
                />
              </label>
            ))}
          </div>
        )}
        {!a.can_answer && <p className="nx-ask__note" data-testid="inbox-approval-readonly"><Icon name="eye" />{t('inbox.approvals.readOnly')}</p>}
        {error && <p className="nx-ask__note nx-ask__note--error" role="alert"><Icon name="alert-circle" />{error}</p>}
        {a.can_answer && (
          <div className="nx-ask__acts">
            <Button variant="primary" size="sm" icon="check" disabled={!!busy} onClick={() => answer(true)} data-testid="inbox-approval-approve">
              {editing ? t('inbox.approvals.approveEdited') : t('inbox.approvals.approve')}
            </Button>
            <Button variant="ghost" size="sm" icon="close" disabled={!!busy} onClick={() => answer(false)} data-testid="inbox-approval-reject">
              {t('inbox.approvals.reject')}
            </Button>
            {a.can_edit && fields.length > 0 && !editing && (
              <Button variant="ghost" size="sm" icon="edit" disabled={!!busy} onClick={() => setEditing(true)} data-testid="inbox-approval-edit">
                {t('inbox.approvals.edit')}
              </Button>
            )}
          </div>
        )}
      </div>
    </li>
  )
}

// The requests of automations that wait for the person, at the top of the
// Inbox. An answered request leaves a one-line receipt until the list reads
// again after the read that the answer asks for.
export default function ApprovalsWaiting({ approvals }) {
  const { t, i18n } = useTranslation('chats')
  const titleId = useId()
  const [receipts, setReceipts] = useState({})
  const { items, off, reads, refresh } = approvals
  const done = Object.entries(receipts).filter(([, r]) => reads < r.at + 2)
  if (items.length === 0 && !off && done.length === 0) return null

  const onAnswered = (id, what) => {
    setReceipts(r => ({ ...r, [id]: { what, at: reads } }))
    refresh()
  }
  const answered = new Set(done.map(([id]) => id))
  const open = items.filter(a => !answered.has(a.id))

  return (
    <section className="nx-asks" aria-labelledby={titleId} data-testid="inbox-approvals">
      <h3 id={titleId} className="nx-day">{t('inbox.approvals.title')}</h3>
      {off && (
        <Callout tone="warn" className="nx-asks__off" testId="inbox-approvals-off" title={t('inbox.approvals.offTitle')}>
          {t('inbox.approvals.offBody')}
        </Callout>
      )}
      {open.length > 0 && (
        <ul className="nx-list">
          {open.map(a => <ApprovalCard key={a.id} a={a} t={t} locale={i18n.language} onAnswered={onAnswered} />)}
        </ul>
      )}
      {done.map(([id, { what }]) => (
        <p key={id} className="nx-note nx-note--ok" role="status" data-testid="inbox-approval-receipt">
          <Icon name="check-circle" />{t(`inbox.approvals.receipt.${what}`)}
        </p>
      ))}
    </section>
  )
}
