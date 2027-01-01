import { memo, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars
import { Link } from 'react-router-dom'
import { failureView } from '../../utils/chatFailure'
import { renderMarkdown } from '../../utils/markdown'
import { escapeHtml } from './chatText'
import { messageParts } from '../../utils/chatAttachments'
import { spaceSafeLinks } from '../../utils/chatMedia'
import { backendsApi } from '../../utils/api'
import { useUpdates } from '../../contexts/UpdatesContext'
import { updateForBackend } from '../../utils/updates'
// eslint-disable-next-line no-unused-vars
import { InvokedChip } from './CommandCards'
// eslint-disable-next-line no-unused-vars -- used in JSX
import WakeLine from './WakeLine'
// eslint-disable-next-line no-unused-vars
import MessageAttachments from './Attachments'
// eslint-disable-next-line no-unused-vars
import { ActivityGroup, ActivityProposals, StreamingFlow } from './ActivityFold'
import { liveSteps } from '../../utils/chatLive'
import { wakeOf } from '../../utils/chatLoops'
import Icon from '../Icon'
// eslint-disable-next-line no-unused-vars
import { SenderLine } from './ConnectorChat'
// eslint-disable-next-line no-unused-vars
import AddonSlot from '../../addons/AddonSlot'
// eslint-disable-next-line no-unused-vars
import { AssistantAvatar } from '../wellknown/Identity'
// eslint-disable-next-line no-unused-vars
import ReadAloudButton from './ReadAloudButton'
// eslint-disable-next-line no-unused-vars
import Prose from './Prose'
// eslint-disable-next-line no-unused-vars
import StreamingMarkdown from './StreamingMarkdown'

// A turn that failed: the reason in plain words, what to do about it, a Retry
// that goes on from where the turn stopped (the lines before it stay) and,
// apart, the cleaned technical detail.
// failure says why (see utils/chatFailure.js); without it the card still shows
// that the turn failed and offers the Retry. For a turn a restart interrupted,
// auto says what the page does by itself (see utils/turnResume.js): wait, then
// resume; the person can stop it or give up and retry.
// The update of the backend that was too old for the model. It shows for an
// administrator when the server knows a newer build of that backend; it starts
// the same upgrade as the Changes page and leaves the retry to the person, since
// the upgrade runs for a while and the Operate badge follows it.
function OutdatedBackendAction({ backend }) {
  const { t } = useTranslation('chat')
  const updates = useUpdates()
  const row = updateForBackend(updates && updates.rows, backend)
  const [phase, setPhase] = useState('idle')
  if (!row) return null
  const start = async () => {
    setPhase('busy')
    try {
      await backendsApi.upgrade(row.name)
      setPhase('started')
      if (updates.refresh) updates.refresh()
    } catch {
      setPhase('failed')
    }
  }
  return (
    <>
      <button type="button" className="cx-btn cx-btn--primary" onClick={start} disabled={phase === 'busy' || phase === 'started'} data-testid="chat-error-update-backend">
        {phase === 'busy' || phase === 'started' ? t('error.updateBackendBusy') : t('error.updateBackend', { backend: row.name })}
      </button>
      <Link to="/app/changes?tab=available&filter=ready" className="cx-btn" data-testid="chat-error-updates">{t('error.openUpdates')}</Link>
      {phase === 'started' && <span className="text-note" role="status" data-testid="chat-error-update-started">{t('error.updateBackendStarted', { backend: row.name })}</span>}
      {phase === 'failed' && <span className="text-note" role="alert" data-testid="chat-error-update-failed">{t('error.updateBackendFailed')}</span>}
    </>
  )
}

export function ErrorCard({ failure, isAdmin, kept, onRetry, canRetry, auto, onStopTrying }) {
  const { t } = useTranslation(['chat', 'models'])
  const view = failureView(t, failure, { isAdmin })
  // The detail is shown only when it says more than the reason does.
  const detail = view.detail && view.detail !== view.reason ? view.detail : ''
  const interrupted = failure?.code === 'interrupted'
  const phase = interrupted ? auto?.phase || 'idle' : 'idle'
  const progress = phase === 'waiting' || phase === 'resuming' || phase === 'server' || phase === 'exhausted'
    ? t(`error.resume.${phase}`, { seconds: auto.seconds, attempt: auto.attempt, max: auto.max })
    : ''
  return (
    <div className="cx-error" role="alert" data-testid="chat-error" data-code={failure?.code || undefined} data-phase={interrupted ? phase : undefined}>
      <Icon name="alert-circle" className="cx-error__icon" />
      <div className="cx-error__main">
        <h3>{interrupted ? t('error.titleInterrupted') : t('error.title')}</h3>
        <p data-testid="chat-error-reason">{view.reason}{kept ? ` ${t('error.kept')}` : ''}</p>
        {view.hint && <p className="text-note" data-testid="chat-error-hint">{view.hint}</p>}
        {progress && <p className="text-note" role="status" data-testid="chat-error-resume">{progress}</p>}
        <div className="cx-error__acts">
          <button type="button" className="cx-btn cx-btn--primary" onClick={onRetry} disabled={!canRetry || phase === 'resuming'}>
            {t('error.retry')}
          </button>
          {phase === 'waiting' && (
            <button type="button" className="cx-btn" onClick={onStopTrying} data-testid="chat-error-stop">
              {t('error.resume.stop')}
            </button>
          )}
          {view.outdatedBackend && isAdmin && <OutdatedBackendAction backend={view.outdatedBackend} />}
          {isAdmin && failure?.code === 'cloud_authorization' && failure.model && (
            <Link to={`/app/models/${encodeURIComponent(failure.model)}?tab=authorization`} className="cx-btn" data-testid="chat-authorize">
              {t('models:page.tabs.authorization')}
            </Link>
          )}
          {view.backendsLink && (
            <Link to="/app/backends" className="cx-btn" data-testid="chat-error-backends">
              {t('error.openBackends')}
            </Link>
          )}
          <a href="/app/traces?tab=backend" className="chat-error-trace-link">
            <Icon name="waveform" /> {t('errors.viewTraces')}
          </a>
        </div>
        {detail && (
          <details className="cx-error__detail">
            <summary>{t('error.detail')}</summary>
            <pre data-testid="chat-error-detail">{detail}</pre>
          </details>
        )}
      </div>
    </div>
  )
}

// The time a message was written, from the transcript line's At. A line without
// a usable time (a message still being sent, or the Go zero time) shows nothing.
function MessageTime({ at, className }) {
  const { i18n } = useTranslation('chat')
  const when = at ? new Date(at) : null
  if (!when || Number.isNaN(when.getTime()) || when.getTime() < Date.UTC(2000, 0, 1)) return null
  return (
    <time className={className} dateTime={when.toISOString()} title={when.toLocaleString(i18n.language)} data-testid="message-time">
      {when.toLocaleTimeString(i18n.language, { hour: '2-digit', minute: '2-digit' })}
    </time>
  )
}

// Who is the line above a reply: whether the model is loaded and its name.
// With an identity (the name or the picture of persona.json) it shows the
// assistant first and the model after it, smaller. The time of the reply ends it.
function Who({ model, warm, identity, at }) {
  const named = identity && (identity.name || identity.avatar)
  return (
    <div className="cx-who">
      <span className={`home-dot${warm ? '' : ' home-dot--cold'}`} aria-hidden="true" />
      {named && <AssistantAvatar avatar={identity.avatar} name={identity.name} size="xs" testId="chat-assistant-avatar" />}
      {named && identity.name && <b className="cx-who__name" data-testid="chat-assistant-name">{identity.name}</b>}
      {model && (named ? <span className="cx-who__model">{model}</span> : <b>{model}</b>)}
      <MessageTime at={at} className="cx-who__time" />
    </div>
  )
}

// One message. The reader's messages are raised blocks on the right, the
// model's are plain prose with its name above. Actions show on hover, on focus
// and on the last message; the message itself takes focus so the arrow keys and
// C, E, B and R work from the keyboard. The server keeps the transcript: Edit
// replaces your message and runs the chat again from it, Regenerate answers the
// last message again, and Branch copies the chat up to the message into a new one.
function ChatMessage({
  msg, isLast, model, warm, busy, activityItems, proposalItems, actions, conversationId, canRegenerate, proposalTick, identity, files, onOpenFile, taken,
}) {
  const { t } = useTranslation('chat')
  const isUser = msg.role === 'user'
  const isAssistant = msg.role === 'assistant'
  // The words of a message of the person, without the list of files that an
  // old message holds in its text: the files show as chips.
  const { text, attachments } = useMemo(() => messageParts(msg), [msg])
  const index = msg.seq
  // A wait woke the model with this message: nobody typed it.
  const wake = isUser ? wakeOf(msg) : null
  // A message that was not sent leaves by folding its height and the gap and
  // margin it takes to nothing while it fades, so what is above it moves gradually and
  // the thread does not jump when the row goes.
  const rowRef = useRef(null)
  useLayoutEffect(() => {
    const el = rowRef.current
    if (!msg.failed || !el) return
    const gap = parseFloat(getComputedStyle(el.parentElement).rowGap) || 0
    el.style.height = `${el.offsetHeight}px`
    el.style.overflow = 'hidden'
    void el.offsetHeight // the start of the transition
    el.style.height = '0px'
    el.style.marginBottom = `-${gap}px`
    el.style.marginTop = '0px' // the space a reply above leaves before a message of yours
  }, [msg.failed])
  // The draft of an edit of your message, or null.
  const [draft, setDraft] = useState(null)
  // Always post when there is text: both Send edit and Resend re-run from
  // here (see actions.editHelp). Skipping an unchanged draft made the button
  // look dead, especially on a last user message that never got a reply.
  const draftTrimmed = draft === null ? '' : draft.trim()
  const editUnchanged = draft !== null && draftTrimmed === text.trim()
  const saveEdit = () => {
    setDraft(null)
    if (draftTrimmed) actions.edit(index, draftTrimmed)
  }

  const html = useMemo(() => {
    if (isUser || !text) return ''
    return renderMarkdown(spaceSafeLinks(text))
  }, [isUser, text])

  const onKeyDown = (e) => {
    if (e.target !== e.currentTarget || e.metaKey || e.ctrlKey || e.altKey) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      actions.focusRelative(index, e.key === 'ArrowDown' ? 1 : -1)
    } else if (e.key === 'c') {
      e.preventDefault()
      actions.copy(text)
    } else if (e.key === 'e' && isUser && !wake && !busy) {
      e.preventDefault()
      setDraft(text)
    } else if (e.key === 'b' && !busy && !actions.forkBlocked) {
      e.preventDefault()
      actions.fork(index)
    } else if (e.key === 'r' && canRegenerate) {
      e.preventDefault()
      actions.regenerate(index)
    }
  }

  return (
    <article
      className={`cx-msg cx-msg--${wake ? 'wake' : (isUser ? 'user' : 'model')}`}
      ref={rowRef}
      data-testid="chat-message"
      data-role={msg.role}
      data-index={index}
      data-last={isLast || undefined}
      data-handoff={msg.handoff || undefined}
      data-settled={msg.settled || undefined}
      data-taken={taken || undefined}
      data-sending={msg.sending || undefined}
      data-failed={msg.failed || undefined}
      tabIndex={0}
      onKeyDown={onKeyDown}
      aria-label={wake ? t('message.wake') : isUser ? t('message.you') : (identity?.name || model || t('message.assistant'))}
    >
      {isAssistant && <Who model={model} warm={warm} identity={identity} at={msg.at} />}
      {activityItems && <ActivityGroup items={activityItems} id={`cx-act-${index}`} withProposals={false} failedHint={msg.failedCalls} />}

      {isUser && draft !== null ? (
        <div className="cx-bubble cx-bubble--edit" data-testid="message-edit">
          <textarea
            className="cx-ta"
            aria-label={t('actions.editMessage')}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              e.stopPropagation()
              if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); saveEdit() }
              if (e.key === 'Escape') { e.preventDefault(); setDraft(null) }
            }}
            autoFocus
          />
          <p className="cx-help">{t('actions.editHelp')}</p>
          <span className="cx-pending__acts">
            <button type="button" className="cx-btn cx-btn--primary" onClick={saveEdit} disabled={!draftTrimmed}>
              {t(editUnchanged ? 'actions.editResend' : 'actions.editSend')}
            </button>
            <button type="button" className="cx-btn" onClick={() => setDraft(null)}>{t('actions.editCancel')}</button>
          </span>
        </div>
      ) : wake ? (
        <WakeLine wake={wake} text={text} at={msg.at} id={`cx-wake-${index}`} />
      ) : isUser ? (
        <>
          {msg.sender && <SenderLine sender={msg.sender} at={msg.at} />}
          {msg.loop && (
            <span className="cx-msg__loop" data-testid="message-loop-label">
              <Icon name="repeat" /> {t('message.loopRun', { run: msg.loop.run })}
            </span>
          )}
          <InvokedChip invoked={msg.invoked} />
          <MessageAttachments attachments={attachments} />
          {(text || (attachments.length === 0 && !msg.invoked)) && (
            <div className="cx-bubble" data-testid="message-content">
              {text && <div className="cx-text" dangerouslySetInnerHTML={{ __html: escapeHtml(text) }} />}
            </div>
          )}
          <MessageTime at={msg.at} className="cx-msg__time" />
        </>
      ) : (
        text && <Prose html={html} files={files} onOpenFile={onOpenFile} />
      )}

      {(proposalItems ?? activityItems) && <ActivityProposals items={proposalItems ?? activityItems} proposalTick={proposalTick} />}

      {!wake && <div className="cx-acts" data-testid="message-actions">
        <button type="button" className="cx-icobtn" onClick={() => actions.copy(text)} title={t('actions.copy')} aria-label={t('actions.copy')}>
          <Icon name="copy" />
        </button>
        {isAssistant && !busy && <ReadAloudButton id={`${conversationId || 'draft'}:${index}`} text={text} />}
        {isUser && !busy && draft === null && (
          <button type="button" className="cx-icobtn" onClick={() => setDraft(text)} title={t('actions.editMessage')} aria-label={t('actions.editMessage')}>
            <Icon name="pencil" />
          </button>
        )}
        {canRegenerate && (
          <button type="button" className="cx-icobtn" onClick={() => actions.regenerate(index)} title={t('actions.regenerate')} aria-label={t('actions.regenerate')}>
            <Icon name="refresh" />
          </button>
        )}
        {!busy && (
          <button type="button" className="cx-icobtn" onClick={() => actions.fork(index)} disabled={Boolean(actions.forkBlocked)} title={actions.forkBlocked || t('actions.branch')} aria-label={t('actions.branch')}>
            <Icon name="git-branch" />
          </button>
        )}
        {conversationId && <AddonSlot slot="chat.message.actions" context={{ conversationId, messageId: String(index), role: msg.role }} />}
      </div>}
    </article>
  )
}

// Tool-less rows that sit between messages: a run of reasoning and tool entries
// that no assistant message follows yet.
export function ActivityRow({ items, id, proposalTick, withProposals = true }) {
  return (
    <div className="cx-row">
      <ActivityGroup items={items} id={id} proposalTick={proposalTick} withProposals={withProposals} />
    </div>
  )
}

// The cards of the proposals of a turn that has no message to hold them (the
// turn is still streaming, or the model has not said anything yet). The page
// draws it after the streaming turn, so the card stays below the text.
export function ProposalsRow({ items, proposalTick }) {
  return (
    <div className="cx-row" data-testid="chat-proposals">
      <ActivityProposals items={items} proposalTick={proposalTick} />
    </div>
  )
}

// A piece of the live turn's prose. Before a tool call follows it, it is the
// answer; once one does, it is a note, and the same element changes its style.
// eslint-disable-next-line no-unused-vars
function LiveText({ text, note, files, onOpenFile }) {
  return (
    <li className={`cx-note${note ? '' : ' cx-note--answer'}`} data-testid={note ? 'chat-note' : 'chat-answer'}>
      <StreamingMarkdown text={text} className={note ? '' : 'cx-prose--live'} files={files} onOpenFile={onOpenFile} />
    </li>
  )
}

// The reply while it is still coming, in the order it happened (see
// StreamingFlow): thoughts, the notes the model said before its calls, the
// calls, and the answer. Before anything has arrived, whatever the page says
// the model is waiting for (a load card, or quiet dots).
export function StreamingTurn({ model, warm, live, waiting, identity, files, onOpenFile }) {
  const idle = liveSteps(live).steps.length === 0 && !live.text
  const renderText = ({ key, text, note }) => <LiveText key={key} text={text} note={note} files={files} onOpenFile={onOpenFile} />
  return (
    <article className="cx-msg cx-msg--model" data-testid="chat-streaming" aria-busy="true">
      <Who model={model} warm={warm} identity={identity} />
      <StreamingFlow live={live} renderText={renderText} />
      {idle && waiting}
    </article>
  )
}

export default memo(ChatMessage)
