/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button } from '../ui'
import MessageAttachments from './Attachments'
import { foldQueue } from '../../utils/queuedMessages'
import './queued.css'

// The words of a message that waits: five lines, then Show all.
function QueuedText({ id, text }) {
  const { t } = useTranslation('chats')
  const ref = useRef(null)
  const [open, setOpen] = useState(false)
  const [long, setLong] = useState(false)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || open) return undefined
    const measure = () => setLong(el.scrollHeight > el.clientHeight + 1)
    measure()
    if (typeof ResizeObserver === 'undefined') return undefined
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [text, open])
  return (
    <>
      <div className="cx-text cx-queued__text" id={id} ref={ref} data-clamp={!open || undefined}>{text}</div>
      {(long || open) && (
        <button type="button" className="cx-link cx-queued__more" aria-expanded={open} aria-controls={id} onClick={() => setOpen(o => !o)}>
          {t(open ? 'pending.showLess' : 'pending.showAll')}
        </button>
      )}
    </>
  )
}

function QueuedEditor({ edit, message, editor }) {
  const { t } = useTranslation('chats')
  const ref = useRef(null)
  const noteId = useId()
  useLayoutEffect(() => {
    const el = ref.current
    el.focus()
    el.setSelectionRange(el.value.length, el.value.length)
    el.closest('.cx-queued__edit').scrollIntoView({ block: 'nearest' })
  }, [])
  // The box grows with the text up to the limit of the style.
  useLayoutEffect(() => {
    const el = ref.current
    el.style.height = 'auto'
    el.style.height = `${el.scrollHeight + 2}px`
  }, [edit.text])
  const onKeyDown = (e) => {
    e.stopPropagation()
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); editor.save() }
    if (e.key === 'Escape') { e.preventDefault(); editor.discard() }
  }
  return (
    <div className="cx-bubble cx-bubble--edit cx-queued__edit" data-testid="queued-edit">
      <textarea
        ref={ref} className="cx-ta cx-queued__ta" rows={1} aria-label={t('pending.editLabel')} aria-describedby={noteId}
        value={edit.text} onChange={(e) => editor.setText(e.target.value)} onKeyDown={onKeyDown}
      />
      <MessageAttachments attachments={message.attachments} />
      {edit.error && (
        <p className="cx-help cx-help--err" role="alert">
          {edit.error === 'elsewhere' ? t('pending.elsewhereError') : t('pending.saveFailed', { message: edit.error })}
        </p>
      )}
      <div className="cx-queued__editfoot">
        <span className="cx-queued__note" id={noteId}>{message.attachments?.length > 0 ? t('pending.filesStay') : t('pending.keys')}</span>
        <Button variant="ghost" size="sm" onClick={editor.discard}>{t('pending.discard')}</Button>
        <Button variant="primary" size="sm" onClick={editor.save} busy={edit.saving} disabled={!edit.text.trim()}>{t('pending.save')}</Button>
      </div>
    </div>
  )
}

function QueuedRow({ message, edit, editor, onRemove, sending }) {
  const { t } = useTranslation('chats')
  const id = useId()
  if (edit) return <li className="cx-queued__row" data-testid="pending-row"><QueuedEditor edit={edit} message={message} editor={editor} /></li>
  return (
    <li className="cx-queued__row" data-testid="pending-row" data-sending={sending || undefined}>
      <div className="cx-queued__item">
        <div className="cx-bubble cx-queued__bubble">
          {message.text ? <QueuedText id={id} text={message.text} /> : <span id={id} hidden>{message.attachments?.map(a => a.name).join(', ')}</span>}
          <MessageAttachments attachments={message.attachments} />
        </div>
        {!sending && (
          <span className="cx-queued__acts">
            {!message.held && (
              <button type="button" className="cx-icobtn" onClick={() => editor.open(message)} title={t('pending.edit')} aria-label={t('pending.edit')} aria-describedby={id}>
                <Icon name="pencil" />
              </button>
            )}
            <button type="button" className="cx-icobtn" onClick={() => onRemove(message.id)} title={t('pending.remove')} aria-label={t('pending.remove')} aria-describedby={id}>
              <Icon name="close" />
            </button>
          </span>
        )}
      </div>
      {message.held && <span className="cx-queued__note"><Icon name="pencil" /> {t('pending.elsewhere')}</span>}
    </li>
  )
}

const ICONS = { line: 'hourglass', next: 'clock', loading: 'clock', held: 'pencil' }

// One line for the whole group: what it waits for and what the person can do.
function QueueStatus({ state, count, wait, lang, onSendNow, onStopWaiting, onRemoveAll }) {
  const { t } = useTranslation('chats')
  let words
  if (state.kind === 'line') {
    const since = new Date(wait.since).toLocaleTimeString(lang, { hour: '2-digit', minute: '2-digit' })
    words = `${t(wait.place > 1 ? 'pending.line.place' : 'pending.line.next', { place: wait.place, since })} · ${t(wait.scope === 'server' ? 'pending.line.server' : 'pending.line.agent', { going: wait.going, limit: wait.limit })}`
  } else {
    words = t(`pending.${state.kind}`, { count, minutes: Math.round((wait?.timeout_seconds || 0) / 60) })
  }
  return (
    <div className="cx-queued__foot" data-hold={state.send || undefined}>
      <span className="cx-queued__status" role="status" data-testid={state.kind === 'line' ? 'chat-wait' : 'queued-status'} data-kind={state.kind} data-place={wait?.place || undefined}>
        <Icon name={ICONS[state.kind] || 'pause'} />
        <span>{words}{state.send && <>. <span className="cx-queued__also">{t('pending.also', { count })}</span></>}</span>
      </span>
      {state.kind === 'line' && <button type="button" className="cx-link" onClick={onStopWaiting} data-testid="chat-wait-stop">{t('pending.line.stop')}</button>}
      {onRemoveAll && <button type="button" className="cx-link cx-link--danger" onClick={onRemoveAll}>{t('pending.removeAll')}</button>}
      {state.send && <Button variant="primary" size="sm" onClick={onSendNow}>{t('composer.sendNow')}</Button>}
    </div>
  )
}

// The messages that wait for the model, at the end of the thread: bubbles with
// a dashed edge, which turns solid when the model takes them. Why they wait (a
// running turn, a Stop, a failure, the line of the agent) is one line under them.
//
//   state     what they wait for (queueState)
//   editor    the edit of one of them (useQueuedEdit)
//   sending   a message on its way to the queue (utils/optimisticSend.js)
export default function QueuedMessages({ pending, state, editor, sending, wait, lang, onSendNow, onStopWaiting, onRemove, onRemoveAll }) {
  const { t } = useTranslation('chats')
  const [open, setOpen] = useState(false)
  const listId = useId()
  const { early, shown } = foldQueue(pending)
  const edit = editor.edit
  // A message being edited is never behind the fold.
  const unfolded = open || early.some(p => p.id === edit?.id)
  const row = (p) => <QueuedRow key={p.id} message={p} edit={edit?.id === p.id ? edit : null} editor={editor} onRemove={onRemove} />
  const count = pending.length + (sending ? 1 : 0)
  return (
    <section className="cx-queued" data-testid="pending-list" aria-label={t('pending.label')}>
      {early.length > 0 && (
        <button type="button" className="cx-queued__fold" aria-expanded={unfolded} aria-controls={listId} onClick={() => setOpen(!unfolded)} data-testid="queued-fold">
          {t('pending.earlier', { count: early.length })} <Icon name="chevron-right" />
        </button>
      )}
      <ol className="cx-queued__list" id={listId}>
        {unfolded && early.map(row)}
        {shown.map(row)}
        {sending && (
          <QueuedRow
            key={sending.key} sending editor={editor}
            message={{ id: sending.key, text: sending.text, attachments: sending.files.map(f => ({ path: '', name: f.name, size: f.size, mime: f.type })) }}
          />
        )}
      </ol>
      <QueueStatus
        state={state} count={count} wait={wait} lang={lang} onSendNow={onSendNow} onStopWaiting={onStopWaiting}
        onRemoveAll={early.length > 0 ? onRemoveAll : undefined}
      />
    </section>
  )
}

// The model took the message, or somebody removed it, while it was edited: the
// words of the person are in the message box, or here when the box was in use.
export function QueuedEditNotice({ notice, onUse, onDismiss }) {
  const { t } = useTranslation('chats')
  const what = !notice.text ? 'same' : notice.boxed ? 'boxed' : 'kept'
  return (
    <div className="cx-notice cx-queued-notice" role="alert" data-testid="queued-notice" data-why={notice.why}>
      <div className="cx-queued-notice__body">
        <p>{t(`pending.${notice.why}.${what}`)}{notice.text && notice.files && notice.why === 'taken' ? ` ${t('pending.filesWent')}` : ''}</p>
        {what === 'kept' && <blockquote className="cx-queued-notice__text">{notice.text}</blockquote>}
      </div>
      <span className="cx-queued-notice__acts">
        {what === 'kept' && <button type="button" className="cx-link" onClick={onUse}>{t('pending.addToBox')}</button>}
        <button type="button" className="cx-link" onClick={onDismiss}>{t('errors.dismiss')}</button>
      </span>
    </div>
  )
}
