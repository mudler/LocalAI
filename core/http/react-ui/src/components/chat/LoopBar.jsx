/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import Button from '../ui/Button'
import { usePhone } from '../../hooks/usePhone'
import { hhmm, historyNote, isWait, loopEvery, loopSummary, reportLine, shortId, trayNote, trayView } from '../../utils/chatLoops'

// The clock of what counts down in the tray: it ticks once a second while `on`.
function useNow(on) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return undefined
    setNow(Date.now())
    const id = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(id)
  }, [on])
  return now
}

// The first loop of a chat waits here: every run costs tokens, so the person
// says yes once per chat. Start makes it active, Cancel removes it. The server
// keeps the pending loop with the chat, so a reload shows the row again.
function PendingRow({ loop, chatId, chat }) {
  const { t } = useTranslation('chats')
  const [busy, setBusy] = useState(false)
  const act = async (call) => {
    setBusy(true)
    try { await call() } finally { setBusy(false) }
  }
  const question = loop.interval_seconds > 0
    ? t('loops.confirm.every', { every: loopEvery(t, loop.interval_seconds) })
    : t('loops.confirm.selfPaced')
  return (
    <li className="cx-tray__row" data-tone="warn" data-testid="loop-confirm">
      <div className="cx-tray__line cx-tray__line--ask" role="group" aria-label={question}>
        <Icon name="repeat" className="cx-tray__icon" />
        <span className="cx-tray__text">
          <b className="cx-tray__title">{question}</b>
          <span className="cx-tray__meta" title={loop.prompt}>{loop.prompt}</span>
        </span>
        <span className="cx-tray__ask">
          <Button size="sm" variant="primary" disabled={busy} onClick={() => act(() => chat.setLoopState(chatId, loop.id, 'active'))} data-testid="loop-confirm-start">
            {t('loops.confirm.start')}
          </Button>
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => act(() => chat.stopLoop(chatId, loop.id))} data-testid="loop-confirm-cancel">
            {t('loops.confirm.cancel')}
          </Button>
        </span>
      </div>
    </li>
  )
}

// How many of the counted items are done: a piece for each one, or one bar when
// there are too many to tell apart. The words are in the line beside it.
const MAX_PIECES = 8
function Progress({ done, total, failed }) {
  if (total > MAX_PIECES) {
    return <svg className="cx-tray__bar" viewBox="0 0 100 1" preserveAspectRatio="none" aria-hidden="true"><rect width={(done / total) * 100} height="1" /></svg>
  }
  return (
    <span className="cx-tray__pieces" aria-hidden="true">
      {Array.from({ length: total }, (_, i) => <i key={i} data-on={i < done || undefined} data-bad={(failed && i === total - 1 && done < total) || undefined} />)}
    </span>
  )
}

// What the person can do with a row, as [{ id, label, danger, run }].
function rowActions(t, row, { chat, chatId, onSeen }) {
  const { kind, item, live, view } = row
  if (kind === 'job') {
    return live
      ? [{ id: 'stop', label: t('loops.job.stop'), danger: true, off: item.state === 'ending', run: () => chat.stopJob(chatId, item.id) }]
      : [{ id: 'dismiss', label: t('loops.actions.dismiss'), run: () => onSeen(item.id) }]
  }
  const state = to => () => chat.setLoopState(chatId, item.id, to)
  const remove = () => chat.stopLoop(chatId, item.id)
  if (!live) return [{ id: 'dismiss', label: t('loops.actions.dismiss'), run: remove }]
  const acts = []
  if (item.state === 'paused') acts.push({ id: 'resume', label: t('loops.actions.resume'), run: state('active') })
  else if (kind === 'loop' && !view.phase) acts.push({ id: 'pause', label: t('loops.actions.pause'), run: state('paused') })
  acts.push({ id: 'stop', label: t('loops.actions.stop'), danger: true, run: remove })
  return acts
}

// One wait, loop or job: an icon and words for how it stands, the short line
// under the title and what the person can do. It opens to the details. On a
// phone the actions are with the details, so the title keeps its room.
function TrayRow({ row, phone, chatId, chat, onSeen }) {
  const { t } = useTranslation('chats')
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const { kind, item, view } = row
  const bodyId = `tray-${kind}-${item.id}`
  const press = async (run) => {
    setBusy(true)
    try { await run() } finally { setBusy(false) }
  }
  const acts = (
    <span className="cx-tray__acts">
      {rowActions(t, row, { chat, chatId, onSeen }).map(a => (
        <button key={a.id} type="button" className={`cx-link${a.danger ? ' cx-link--danger' : ''}`} disabled={busy || a.off}
          aria-label={`${a.label}: ${view.title}`} onClick={() => press(a.run)} data-testid={`${kind}-${a.id}`}>
          {a.label}
        </button>
      ))}
    </span>
  )
  return (
    <li className="cx-tray__row" data-tone={view.tone} data-open={open || undefined} data-testid={`${kind}-row`} data-id={item.id}
      data-state={item.state} data-phase={view.phase} data-end={view.end || undefined} data-kind={view.kind}>
      <div className="cx-tray__line">
        <button type="button" className="cx-tray__toggle" aria-expanded={open} aria-controls={open ? bodyId : undefined}
          onClick={() => setOpen(o => !o)} data-testid="tray-row-toggle">
          <Icon name={view.icon} className="cx-tray__icon" />
          <span className="cx-tray__text">
            <b className="cx-tray__title" data-testid="tray-title">{view.title}</b>
            <span className="cx-tray__meta" data-testid="tray-meta">{view.meta}</span>
          </span>
        </button>
        {view.progress && <Progress {...view.progress} failed={view.tone === 'error'} />}
        {!phone && acts}
        <Icon name="chevron-right" className="cx-tray__chev" />
      </div>
      {open && (
        <div className="cx-tray__body" id={bodyId} data-testid="tray-row-body">
          <ul className="cx-tray__facts">
            {view.facts.map(f => <li key={f.key} data-fact={f.key} data-testid={`fact-${f.key}`}>{f.text}</li>)}
            {kind === 'job' && <li data-testid="fact-id"><code>{item.id}</code></li>}
          </ul>
          {phone && acts}
        </div>
      )}
    </li>
  )
}

// What is over, in one line: the earlier rounds of the waits, and the waits,
// loops and jobs that ended. It opens to a list, newest first.
function TrayHistory({ view, chatId, chat }) {
  const { t, i18n } = useTranslation('chats')
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const ended = view.history.filter(h => h.item)
  const clear = async (list) => {
    setBusy(true)
    try {
      for (const h of list) await chat.stopLoop(chatId, h.item.id)
    } finally { setBusy(false) }
  }
  const bodyId = `tray-history-${chatId}`
  return (
    <div className="cx-tray__history" data-open={open || undefined} data-testid="tray-history">
      <div className="cx-tray__line cx-tray__line--history">
        <button type="button" className="cx-tray__toggle" aria-expanded={open} aria-controls={open ? bodyId : undefined}
          onClick={() => setOpen(o => !o)} data-testid="tray-history-toggle">
          <Icon name="chevron-right" className="cx-tray__chev" />
          <span>{historyNote(t, view)}</span>
        </button>
        {open && ended.length > 1 && (
          <button type="button" className="cx-link" disabled={busy} onClick={() => clear(ended)} data-testid="tray-history-clear">{t('loops.tray.clear')}</button>
        )}
      </div>
      {open && (
        <ul className="cx-tray__past" id={bodyId} data-testid="tray-history-body">
          {view.history.map(h => (
            <li key={h.key} data-tone={h.tone} data-testid="tray-past" data-id={h.key}>
              <Icon name={h.icon} className="cx-tray__icon" />
              <span className="cx-tray__text">
                <span className="cx-tray__title">{h.title}</span>
                <span className="cx-tray__meta">{[hhmm(h.at, i18n.language), h.text].filter(Boolean).join(' · ')}</span>
              </span>
              {h.item && (
                <button type="button" className="cx-link" disabled={busy} aria-label={`${t('loops.actions.dismiss')}: ${h.title}`} onClick={() => clear([h])} data-testid="tray-past-dismiss">
                  {t('loops.actions.dismiss')}
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

// From this many rows the tray of a chat starts closed: they would push the
// message box down before the person asked to see them.
const OPEN_ROWS = 4
const OPEN_ROWS_PHONE = 2

// LoopBar is the tray over the message box: one card for everything that goes
// on by itself in the open chat, one row for each wait, loop and job. A failure
// comes first and opens the tray. Give it the chat as key: what is open, and
// what the person put away, belong to one chat.
export default function LoopBar({ loops, jobs = [], chatId, chat }) {
  const { t, i18n } = useTranslation('chats')
  const phone = usePhone()
  const [choice, setChoice] = useState(null)
  const [busy, setBusy] = useState(false)
  const [seen, setSeen] = useState(() => new Set())
  const now = useNow(loops.length > 0 || jobs.length > 0)
  const v = trayView(t, loops, jobs, now, seen, i18n.language)
  // Something new to look at opens the tray, and it stays open when the person
  // puts that away.
  const alerts = [...v.pending.map(l => l.id), ...v.rows.filter(r => r.view.tone === 'error').map(r => r.key)].join(' ')
  const known = useRef(new Set())
  useEffect(() => {
    const ids = alerts.split(' ').filter(Boolean)
    if (ids.some(id => !known.current.has(id))) setChoice(true)
    known.current = new Set(ids)
  }, [alerts])
  if (!chatId || (v.rows.length === 0 && v.pending.length === 0 && v.history.length === 0)) return null

  const history = v.history.length > 0 && <TrayHistory view={v} chatId={chatId} chat={chat} />
  if (v.rows.length === 0 && v.pending.length === 0) {
    return <section className="cx-tray" aria-label={t('loops.tray.region')} data-testid="loop-bar" data-quiet>{history}</section>
  }
  const open = choice ?? (v.attention > 0 || v.rows.length <= (phone ? OPEN_ROWS_PHONE : OPEN_ROWS))
  const failed = v.rows.some(r => r.view.tone === 'error')
  const bodyId = `tray-${chatId}`
  const stopWaits = async () => {
    setBusy(true)
    try {
      for (const w of v.waits) await chat.stopLoop(chatId, w.id)
    } finally { setBusy(false) }
  }
  // A screen reader hears a change of state, not the clock.
  const said = v.rows.filter(r => r.view.state).map(r => `${r.view.title}: ${r.view.state}`).join('. ')
  return (
    <section className="cx-tray" aria-label={t('loops.tray.region')} data-testid="loop-bar" data-tone={failed ? 'error' : undefined} data-open={open || undefined}>
      <p className="visually-hidden" role="status" data-testid="tray-status">{said}</p>
      <div className="cx-tray__line cx-tray__line--head">
        <button type="button" className="cx-tray__toggle" aria-expanded={open} aria-controls={open ? bodyId : undefined}
          onClick={() => setChoice(!open)} data-testid="tray-toggle">
          <b>{t(v.live > 0 ? 'loops.tray.active' : 'loops.tray.done')}</b>
          <span className="cx-tray__note" data-testid="tray-note">{trayNote(t, v, open, now)}</span>
        </button>
        {v.waits.length > 1 && (
          <button type="button" className="cx-link cx-link--danger" disabled={busy} onClick={stopWaits} data-testid="tray-stop-waits">
            {t('loops.tray.stopWaits')}
          </button>
        )}
        <Icon name="chevron-right" className="cx-tray__chev" />
      </div>
      {open && (
        <div className="cx-tray__open" id={bodyId}>
          <ul className="cx-tray__rows" data-testid="tray-rows">
            {v.pending.map(l => <PendingRow key={l.id} loop={l} chatId={chatId} chat={chat} />)}
            {v.rows.map(r => (
              <TrayRow key={r.key} row={r} phone={phone} chatId={chatId} chat={chat} onSeen={id => setSeen(s => new Set(s).add(id))} />
            ))}
          </ul>
          {history}
        </div>
      )}
    </section>
  )
}

// LoopList is the answer to /loop list: every loop of the chat with its ID (the
// start of it, which /loop stop takes), prompt, pace, next run, runs and state.
export function LoopList({ loops, onClose }) {
  const { t, i18n } = useTranslation('chats')
  const list = Array.isArray(loops) ? loops : []
  return (
    <section className="cx-loop-list" aria-label={t('loops.list.title')} data-testid="loop-list">
      <div className="cx-loop-list__head">
        <strong>{t('loops.list.title')}</strong>
        <button type="button" className="cx-link" onClick={onClose} data-testid="loop-list-close">{t('loops.list.close')}</button>
      </div>
      {list.length === 0 ? (
        <p className="cx-loop-list__empty">{t('loops.list.empty')}</p>
      ) : (
        <ul className="cx-loop-list__rows">
          {list.map(l => (
            <li key={l.id} className="cx-loop-list__row" data-testid="loop-list-row">
              <code className="cx-loop-list__id">{shortId(l.id)}</code>
              <span className="cx-loop-list__prompt" title={l.prompt}>{l.prompt}</span>
              <span className="cx-loop-list__meta">
                {isWait(l) ? [t('loops.wait.kind'), loopSummary(t, l)].join(' · ') : [
                  l.interval_seconds > 0 ? t('loops.chip.every', { every: loopEvery(t, l.interval_seconds, true) }) : t('loops.chip.selfPaced'),
                  t(`loops.state.${l.state}`),
                  t('loops.chip.run', { count: l.runs }),
                  l.next && l.state === 'active' && !l.running ? t('loops.chip.next', { time: hhmm(l.next, i18n.language) }) : '',
                  reportLine(t, l),
                ].filter(Boolean).join(' · ')}
              </span>
            </li>
          ))}
        </ul>
      )}
      <p className="cx-loop-list__hint">{t('loops.list.hint')}</p>
    </section>
  )
}
