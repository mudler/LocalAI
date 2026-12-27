import { useContext, useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { NO_CHANGE_SET, groupAddonChanges, outputDownloadPath, toolRefusal } from '../../utils/addonChange'
import { opensAsPage } from '../../addons/artifactViewerModel'
import { SettledChangesContext } from './settledChangesContext'
import { apiUrl } from '../../utils/basePath'
import { addonsApi } from '../../utils/addonsClient'
import { runUndo, undoMessageKey } from '../../utils/addonUndo'
import { fileIcon, fileSize } from '../../utils/fileInfo'
import { formatDuration } from '../../utils/toolLabels'
import { newOperationId } from '../catalog/catalogState'
import { useAddonGlyph, useAddonTitle } from '../../addons/useAddonRegistry'
import { RegistryContext } from '../../addons/registryContext'
import { usable } from '../../addons/registryState'
import { announceProposalWaiting } from '../../utils/waitingChanges'
// eslint-disable-next-line no-unused-vars -- used as JSX below
import { AddonGlyph } from '../addons/AddonBits'
// eslint-disable-next-line no-unused-vars -- used as JSX below
import { Button, Tag } from '../ui'
import Icon from '../Icon'
import './changeCard.css'

// What the change tools of add-ons did in a turn. The add-on's switch for the
// chat is the consent, so a change is made at once and there is no Confirm:
// the card says what was done and whether it can be undone.
//
// One card per add-on ("Ran 5 commands on Devbox", "SSH · 3 output files"),
// folded. Open, it lists one row per operation, with the files the call left
// in the chat under it. "Cannot be undone" is said once, in the header and in
// a quiet line under the rows, never once per call.

// The add-on changes and refusals of a run of tool lines. items are the
// transcript lines of the run, durations their times (ms or null) by index.
export function AddonChanges({ items, durations = [], chatId }) {
  const { t } = useTranslation('chats')
  const tools = (items || []).map((item, idx) => ({ item, idx })).filter(({ item }) => item.role === 'tool')
  const settled = useContext(SettledChangesContext)
  const groups = groupAddonChanges(tools.map(({ item, idx }) => ({ text: item.text, duration: durations[idx] ?? null })), settled)
  const refused = tools.filter(({ item }) => toolRefusal(item.text))
  return (
    <>
      {groups.map(g => <ChangeCard key={`g-${g.addonId}`} group={g} chatId={chatId} />)}
      {refused.map(({ item, idx }) => <RefusalNote key={`r-${item.seq ?? idx}`} text={item.text} t={t} />)}
    </>
  )
}

// The change of one tool line (an MCP App row): the same card, for one call.
export default function ChangeNote({ text, chatId }) {
  return <AddonChanges items={[{ role: 'tool', text }]} chatId={chatId} />
}

// The sentence that says why the changes of a group cannot be undone, or ''.
// A reason the add-on wrote is repeated; the host's default ("no change set")
// is said in plain words for what the calls were.
function noUndoText(group, t) {
  if (group.notUndoable === 0) return ''
  if (group.undoable > 0 || group.waiting > 0) return t('tool.card.someNoUndo', { count: group.notUndoable })
  const reasons = group.reasons.filter(r => r && r !== NO_CHANGE_SET)
  if (reasons.length === 1 && group.reasons.length === 1) return t('tool.card.noUndoWhy', { count: group.notUndoable, reason: reasons[0] })
  return t(group.run ? 'tool.card.noUndoRun' : 'tool.card.noUndo', { count: group.notUndoable })
}

// eslint-disable-next-line no-unused-vars -- used as JSX above
function ChangeCard({ group, chatId }) {
  const { t } = useTranslation('chats')
  const { t: tc, i18n } = useTranslation('chat')
  const title = useAddonTitle(group.addonId) || group.addonId
  const glyph = useAddonGlyph(group.addonId)
  const [open, setOpen] = useState(false)
  const bodyId = useId()
  const count = group.calls.length
  const verb = group.run ? 'ran' : 'changed'
  // A card whose every change waits says so, never that something was made.
  const headline = group.waiting === count
    ? t('tool.card.held', { count })
    : group.connection
      ? t(`tool.card.${verb}On`, { count, name: group.connection })
      : t(`tool.card.${verb}`, { count })
  const facts = [
    title,
    group.files > 0 ? t('tool.card.files', { count: group.files }) : '',
    group.failed > 0 ? t('tool.card.failed', { count: group.failed }) : '',
    group.waiting > 0 ? t('tool.card.waiting', { count: group.waiting }) : '',
    group.undoable > 1 ? t('tool.card.canUndo', { count: group.undoable }) : '',
    group.total !== null ? formatDuration(group.total, tc, i18n.language) : '',
  ].filter(Boolean)
  const noUndo = noUndoText(group, t)
  const allNoUndo = group.notUndoable > 0 && group.notUndoable === count
  // With one change that can be undone, its button stays in the header, so a
  // folded card still offers it.
  const single = group.undoable === 1 ? group.calls.find(c => c.change.undoable) : null
  // The same for one change that waits: its Review button stays in the header.
  const waiting = group.waiting === 1 ? group.calls.find(c => c.change.kind === 'proposed' && c.change.proposalId) : null
  const truncated = group.calls.some(c => c.files.some(f => f.previewTruncated && !isPage(f)))
  return (
    <section className="cx-ccard" data-testid="addon-change-card" data-addon={group.addonId} data-open={open || undefined}>
      <div className="cx-ccard__head">
        <button
          type="button" className="cx-ccard__toggle" aria-expanded={open} aria-controls={bodyId}
          data-testid="addon-change-toggle" onClick={() => setOpen(v => !v)}
        >
          <span className="cx-ccard__icon">
            {glyph ? <AddonGlyph src={glyph} id={group.addonId} name={title} size={20} /> : <Icon name={group.run ? 'terminal' : 'puzzle'} />}
          </span>
          <span className="cx-ccard__titles">
            <span className="cx-ccard__title">{headline}</span>
            <span className="cx-ccard__facts">{facts.join(' · ')}</span>
          </span>
          {allNoUndo && (
            <Tag icon="info" title={noUndo} className="cx-ccard__noundo" testId="addon-change-noundo">{t('tool.card.noUndoTag')}</Tag>
          )}
          <Icon name="chevron-right" className="cx-ccard__chev" />
        </button>
        {(single || waiting) && (
          <span className="cx-ccard__action">
            {single && <UndoChange change={single.change} t={t} />}
            {waiting && <ReviewChange change={waiting.change} t={t} />}
          </span>
        )}
      </div>
      {open && (
        <div className="cx-ccard__body" id={bodyId}>
          <ul className="cx-ccard__calls">
            {group.calls.map(call => (
              <Call key={call.key} call={call} chatId={chatId} withUndo={!single} withReview={!waiting} />
            ))}
          </ul>
          {(noUndo || (group.files > 0 && truncated)) && (
            <p className="cx-ccard__note" data-testid="addon-change-note">
              {[noUndo, group.files > 0 && truncated ? t('tool.card.download') : ''].filter(Boolean).join(' ')}
            </p>
          )}
        </div>
      )}
    </section>
  )
}

// One operation: a state mark, the command or the tool, what the add-on
// counted, the exit code of a failed command and the call's time. Its files
// follow as chips.
// eslint-disable-next-line no-unused-vars -- used as JSX above
function Call({ call, chatId, withUndo, withReview }) {
  const { t } = useTranslation('chats')
  const { t: tc, i18n } = useTranslation('chat')
  const c = call.change
  const waiting = c.kind === 'proposed'
  const state = waiting ? 'waiting' : call.failed ? 'failed' : 'done'
  // The words of the tool name, as the step line reads them.
  const what = call.arg || String(c.tool || '').replace(/-+/g, ' ')
  return (
    <li className="cx-ccard__call" data-testid="addon-change-call" data-state={state}>
      <div className="cx-ccard__row">
        <Icon name={waiting ? 'clock' : call.failed ? 'alert-circle' : 'check'} className="cx-ccard__mark" />
        <code className="cx-ccard__what" title={call.arg || c.tool}>{what}</code>
        {c.count > 0 && <span className="cx-ccard__meta">{t('tool.card.applied', { count: c.count })}</span>}
        {call.failed && <Tag tone="error" mono testId="addon-change-exit">{t('tool.card.exit', { code: c.exitCode })}</Tag>}
        {waiting && <Tag tone="warn">{t('tool.card.notApplied')}</Tag>}
        {withReview && waiting && c.proposalId && <ReviewChange change={c} t={t} />}
        {withUndo && c.undoable && <UndoChange change={c} t={t} />}
        {Number.isFinite(call.duration) && <span className="cx-ccard__time">{formatDuration(call.duration, tc, i18n.language)}</span>}
      </div>
      {call.files.length > 0 && (
        <div className="cx-ccard__files">
          {call.files.map(f => <OutputFile key={f.id} file={f} chatId={chatId} />)}
        </div>
      )}
    </li>
  )
}

// A saved page opens with network access, so one is never offered for
// download. The rule is the file viewer's.
const isPage = (file) => opensAsPage(file.name, file.mediaType)

// A file the call left in the chat. With the start of its text, the chip opens
// it under the row (as text, never as markup) with a Download button; without
// it, the chip downloads the file. A page has neither download, and says so;
// without the start of its text there is nothing of it to see here either.
// eslint-disable-next-line no-unused-vars -- used as JSX above
function OutputFile({ file, chatId }) {
  const { t } = useTranslation('chats')
  const [open, setOpen] = useState(false)
  const previewId = useId()
  const page = isPage(file)
  const href = chatId && !page ? apiUrl(outputDownloadPath(chatId, file)) : ''
  const note = page && <span className="cx-ccard__meta" data-testid="addon-change-nodownload">{t(file.preview ? 'tool.card.pageNoDownload' : 'tool.card.pageSealed')}</span>
  const size = file.size >= 0 ? fileSize(file.size) : ''
  const face = (
    <>
      <Icon name={fileIcon(file.name)} className="cx-ccard__file-icon" />
      <span className="cx-ccard__file-name">{file.name}</span>
      {size && <span className="cx-ccard__file-size">{size}</span>}
    </>
  )
  if (!file.preview) {
    if (!href) return <><span className="cx-ccard__file" data-testid="addon-change-file">{face}</span>{note}</>
    return (
      <a className="cx-ccard__file" data-testid="addon-change-file" href={href} download={file.name} aria-label={t('tool.card.downloadFile', { name: file.name })}>
        {face}<Icon name="download" className="cx-ccard__file-icon" />
      </a>
    )
  }
  return (
    <>
      <button
        type="button" className="cx-ccard__file" data-testid="addon-change-file" aria-expanded={open} aria-controls={previewId}
        onClick={() => setOpen(v => !v)}
      >
        {face}<Icon name="chevron-right" className="cx-ccard__file-chev" />
      </button>
      {open && (
        <div className="cx-ccard__preview" id={previewId} data-testid="addon-change-preview">
          <pre className="cx-ccard__preview-text">{file.preview}</pre>
          <div className="cx-ccard__preview-foot">
            {file.previewTruncated && <span className="cx-ccard__meta">{t('tool.card.previewStart')}</span>}
            {note}
            {href && <Button size="sm" variant="ghost" icon="download" href={href} download={file.name} data-testid="addon-change-download">{t('tool.card.downloadButton')}</Button>}
          </div>
        </div>
      )}
    </>
  )
}

// The Undo button of a change the add-on kept a change set for. It is the
// person's own action: a model has no way to press it. The operation ID is kept
// for the life of the card, so a repeat after an unknown outcome is the same
// undo and never a second one. After use the card says what happened, and a
// refusal (the data moved on, the record expired) says why and changes nothing.
// eslint-disable-next-line no-unused-vars -- used as JSX above
function UndoChange({ change, t }) {
  const [state, setState] = useState({ kind: 'idle' })
  const op = useRef('')
  const press = async () => {
    if (!op.current) op.current = newOperationId()
    setState({ kind: 'busy' })
    const out = await runUndo({ api: addonsApi, addonId: change.addonId, resourceId: change.resourceId, changeId: change.changeId, operationId: op.current })
    // A refusal is final: the card stops offering Undo. An unknown outcome and an
    // outage keep the operation ID, so the next press repeats the same undo.
    if (out.kind !== 'unknown' && out.kind !== 'unavailable') op.current = ''
    setState(out)
  }
  if (state.kind === 'busy') return <span className="cx-ccard__undo-state" role="status">{t('tool.undoing')}</span>
  if (state.kind === 'done' || state.kind === 'already_undone') {
    return <span className="cx-ccard__undo-state" role="status" data-testid="undo-result">{t(undoMessageKey(state.kind), { summary: change.undo })}</span>
  }
  const retry = state.kind === 'unknown' || state.kind === 'unavailable'
  return (
    <>
      {state.kind !== 'idle' && (
        <span className="cx-ccard__undo-state" role="status" data-testid="undo-result">{t(undoMessageKey(state.kind), { detail: state.message || '' })}</span>
      )}
      {(state.kind === 'idle' || retry) && (
        <Button size="sm" icon="undo" data-testid="undo-change" title={change.undo || undefined} onClick={press}>
          {t('tool.undo')}
        </Button>
      )}
    </>
  )
}

// The Review button of a change that waits because its connection asks first.
// It opens the host's approval frame for the stored proposal through the
// registry (presentApproval), the same frame an add-on page opens: Confirm and
// Cancel are the host's, and the server accepts them only from this browser
// session. The frame is tied to a ready UI instance of the add-on, so the
// button holds the add-on (the registry's hold, as its page and slots do) and
// opens the frame once the instance is ready. Without a usable add-on UI the
// button is off and says why. The frame says the outcome; the card keeps its
// row until the confirmed result is stored in the chat.
// eslint-disable-next-line no-unused-vars -- used as JSX above
export function ReviewChange({ change, t }) {
  const registry = useContext(RegistryContext)
  const [state, setState] = useState('idle')
  const held = useRef(null)
  const acquire = registry ? registry.acquire : null
  const allowed = registry ? registry.allowed : false
  // The apps list is read while a waiting change is on screen, so the button
  // knows whether the add-on can show its approval.
  useEffect(() => (acquire && allowed ? acquire() : undefined), [acquire, allowed])
  useEffect(() => () => { held.current?.release(); held.current = null }, [])
  // A held change on screen: the inbox and the Add-ons page read their lists
  // again at once when they do not know it yet, instead of on their next minute.
  useEffect(() => { announceProposalWaiting(change.proposalId) }, [change.proposalId])
  const app = registry ? registry.apps.find(a => a.id === change.addonId) : null
  const instance = registry ? registry.instances.find(i => i.id === change.addonId) : null
  const ready = Boolean(app && instance && instance.status === 'ready' && instance.generation === app.generation)
  const present = registry ? registry.presentApproval : null
  useEffect(() => {
    if (state !== 'opening' || !instance) return
    if (ready) {
      present(change.addonId, instance.generation, change.proposalId)
      setState('idle')
    } else if (instance.status !== 'loading') {
      setState('failed')
    }
  }, [state, ready, instance, present, change.addonId, change.proposalId])
  if (!registry || !change.proposalId) return null
  // Known once the server said whether add-ons are on and, when they are, the
  // apps list was read (or failed).
  const known = registry.known && (!allowed || registry.status !== 'idle')
  const off = known && (!allowed || !usable(app))
  const press = () => {
    if (!allowed || !usable(app)) return
    if (!held.current) held.current = registry.hold(app)
    setState('opening')
  }
  const why = off || state === 'failed' ? t('tool.card.reviewUnavailable') : ''
  return (
    <>
      {why && <span className="cx-ccard__undo-state" role="status" data-testid="addon-change-review-why">{why}</span>}
      <Button
        size="sm" icon="eye" data-testid="addon-change-review" disabled={!known || off || state !== 'idle'}
        onClick={press}
      >
        {t('tool.card.review')}
      </Button>
    </>
  )
}

// A tool call the add-on refused with a typed code: what it means for the
// person, in plain words, and the add-on's own reason when it gave one.
// eslint-disable-next-line no-unused-vars -- used as JSX above
function RefusalNote({ text, t }) {
  const r = toolRefusal(text)
  // The add-on is named by the title the person sees, not by its id.
  const title = useAddonTitle(r?.addonId || '')
  if (!r) return null
  return (
    <div className="cx-change cx-change--refused" role="note" data-testid="tool-refusal" data-code={r.code}>
      {t(`tool.refused.${r.code}`, { addon: title || r.addonId || t('tool.refused.anAddon') })}
      {r.message && r.code !== 'invalid_request' ? ` ${t('tool.refused.said', { message: r.message })}` : ''}
      {r.code === 'invalid_request' ? ` ${r.message}` : ''}
    </div>
  )
}
