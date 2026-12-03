/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The details of a Gmail change that waits for the person, inside the host's
// approval frame: what it does, to whom, and the exact text. The frame owns
// Confirm and Cancel; this card only draws. Addresses and text are drawn as
// text, never as markup.
import { useTranslation } from 'react-i18next'
import { Notice } from '../../../internal/connector-ui/src/controls'
import { ProposalFacts, ProposalFrame, ProposalRow as Row, ProposalText } from '../../../internal/connector-ui/src/addonparts'
import { proposalView } from './proposal'
import './i18n'

export default function ProposalCard({ tool, effects, arguments: args }) {
  const { t } = useTranslation('gmail')
  if (['create-calendar-event', 'update-calendar-event', 'delete-calendar-event', 'create-task-list', 'create-task', 'complete-task', 'update-task', 'delete-task', 'reopen-task'].includes(tool)) {
    const a = args && typeof args === 'object' ? args : {}
    const sample = effects?.sample || {}
    const text = (value) => typeof value === 'string' ? value : ''
    const has = (key) => Object.prototype.hasOwnProperty.call(a, key)
    const addresses = (value) => Array.isArray(value) ? value.filter((v) => typeof v === 'string').join(', ') : ''
    const event = tool.includes('calendar-event')
    const allDay = (value) => /^\d{4}-\d{2}-\d{2}$/.test(text(value))
    return (
      <ProposalFrame ns="gmail" title={t(`approval.action.${tool}`, { defaultValue: tool })}>
        <ProposalFacts>
          <Row label={t('approval.agenda.title')}>{text(sample.title) || text(a.title)}</Row>
          {tool.startsWith('update-') && has('title') && <Row label={t('approval.agenda.newTitle')}>{text(a.title)}</Row>}
          {sample.currentStart && <Row label={t('approval.agenda.currentStart')}>{text(sample.currentStart)}</Row>}
          {sample.currentEnd && <Row label={t(allDay(sample.currentEnd) ? 'approval.agenda.currentEndExclusive' : 'approval.agenda.currentEnd')}>{text(sample.currentEnd)}</Row>}
          {a.start && <Row label={t('approval.agenda.start')}>{text(a.start)}</Row>}
          {a.end && <Row label={t(allDay(a.end) ? 'approval.agenda.endExclusive' : 'approval.agenda.end')}>{text(a.end)}</Row>}
          {has('location') && has('eventId') && <Row label={t('approval.agenda.currentLocation')}>{text(sample.currentLocation) || t('approval.none')}</Row>}
          {has('location') && <Row label={t('approval.agenda.location')}>{text(a.location) || t('approval.none')}</Row>}
          {has('due') && <Row label={t('approval.agenda.due')}>{text(a.due) || t('approval.none')}</Row>}
          {a.taskId && <Row label={t('approval.agenda.taskId')}>{text(a.taskId)}</Row>}
          {a.taskListId && <Row label={t('approval.agenda.taskListId')}>{text(a.taskListId)}</Row>}
          {a.eventId && <Row label={t('approval.agenda.eventId')}>{text(a.eventId)}</Row>}
          {sample.currentAttendees && <Row label={t('approval.agenda.currentAttendees')}>{addresses(sample.currentAttendees) || t('approval.none')}</Row>}
          {has('attendees') && <Row label={t('approval.agenda.attendees')}>{addresses(a.attendees) || t('approval.none')}</Row>}
          {event && <Row label={t('approval.agenda.sendUpdates')}>{t(a.sendUpdates === 'all' ? 'approval.agenda.sendAll' : 'approval.agenda.sendNone')}</Row>}
        </ProposalFacts>
        {has('description') && <ProposalText ns="gmail" label={t('approval.agenda.description')}>{text(a.description) || t('approval.none')}</ProposalText>}
        <Notice tone="warn" role="note">{t('approval.agenda.note')}</Notice>
      </ProposalFrame>
    )
  }
  const v = proposalView(tool, args, effects?.sample)
  const send = v.tool === 'send-draft'
  return (
    <ProposalFrame ns="gmail" title={t(`approval.action.${v.tool}`, { defaultValue: v.tool })}>
      <ProposalFacts>
        <Row label={t('approval.to')} testId="gmail-proposal-to">{v.to || t('approval.none')}</Row>
        {v.cc && <Row label={t('approval.cc')}>{v.cc}</Row>}
        {v.bcc && <Row label={t('approval.bcc')}>{v.bcc}</Row>}
        <Row label={t('approval.subject')} testId="gmail-proposal-subject">{v.subject || t('approval.none')}</Row>
        {v.replyToMessageId && <Row label={t('approval.replyTo')}>{[v.replyToFrom, v.replyToSubject].filter(Boolean).join(' - ') || v.replyToMessageId}</Row>}
        {v.attachments.length > 0 && <Row label={t('approval.attachments')}>{v.attachments.join(', ')}</Row>}
      </ProposalFacts>
      {v.hasBody && (
        <>
          <ProposalText ns="gmail" label={t('approval.text', { bytes: v.bytes })}>{v.body}</ProposalText>
          {v.cut && <p className="cn-muted">{t('approval.cut', { bytes: v.bytes })}</p>}
        </>
      )}
      <Notice tone={send ? 'warn' : 'info'} role="note" testId="gmail-proposal-note">{t(send ? 'approval.sendNote' : 'approval.draftNote')}</Notice>
    </ProposalFrame>
  )
}
