import { useTranslation } from 'react-i18next'
// eslint-disable-next-line no-unused-vars -- used as JSX
import { Link } from 'react-router-dom'
// eslint-disable-next-line no-unused-vars -- used as JSX
import { Button } from '../ui'
import { buttonClass } from '../ui/buttonClass'
import { LEVEL_GLYPH, LEVEL_TONE, reasonView } from '../../utils/chatReach'
import './privacy.css'

// The docs section that says how the level is decided.
export const REACH_DOCS = 'https://localai.io/features/chats/#where-the-data-of-a-chat-goes'

// The shapes drawn inside the shield, one per level, so the level does not
// rest on colour: a tick, an exclamation mark, an arrow going out, a question mark. The outline
// is the kit's shield icon.
const SHIELD = 'M12 3l8 3v6c0 4.5-3.2 7.8-8 9-4.8-1.2-8-4.5-8-9V6z'
const INNER = {
  tick: ['M8.6 12.2l2.4 2.4 4.4-4.9'],
  bang: ['M12 8.2v4.6', 'M12 16h.01'],
  out: ['M8.5 15.5l7-7', 'M10 8.5h5.5V14'],
  question: ['M9.9 9.6a2.2 2.2 0 1 1 3.1 2c-.6.3-1 .8-1 1.4v.3', 'M12 16.2h.01'],
}

// The shield of a level, drawn inline like a kit icon (currentColor, 1em).
export function ShieldGlyph({ level, className = '' }) {
  const glyph = LEVEL_GLYPH[level] || 'question'
  return (
    <svg className={`cx-pshield ${className}`.trim()} viewBox="0 0 24 24" aria-hidden="true" focusable="false" data-glyph={glyph} data-level={level}>
      <path d={SHIELD} />
      {INNER[glyph].map((d) => <path key={d} d={d} />)}
    </svg>
  )
}

// The pill in the chat footer that opens the privacy panel. Its name says the
// level in words; the label hides on a narrow footer and the name stays.
export function PrivacyPill({ level, open, onClick, buttonRef }) {
  const { t } = useTranslation('chat')
  const label = t(`privacy.level.${level}.label`)
  return (
    <button
      ref={buttonRef}
      type="button"
      className="cx-privacy"
      data-testid="chat-privacy"
      data-level={level}
      data-tone={LEVEL_TONE[level]}
      aria-haspopup="dialog"
      aria-expanded={open}
      aria-label={t('privacy.name', { label })}
      title={t(`privacy.level.${level}.summary`)}
      onClick={onClick}
    >
      <ShieldGlyph level={level} />
      <span className="cx-privacy__label">{label}</span>
    </button>
  )
}

// The icon button of the composer's send group, beside Incognito and Live. It
// is a button of the same family (ghost, small, round) with the shield of the
// level inside. The colour follows the level and the shape inside the shield
// (a tick, an exclamation mark, a question mark) says it without colour; the
// name and the tooltip carry the level in words.
export function PrivacyButton({ level, open, onClick, buttonRef }) {
  const { t } = useTranslation('chat')
  const label = t(`privacy.level.${level}.label`)
  const name = t('privacy.name', { label })
  return (
    <button
      ref={buttonRef}
      type="button"
      className={buttonClass({ variant: 'ghost', size: 'sm', iconOnly: true, className: 'home-attach-btn cx-pvbtn' })}
      data-testid="chat-privacy"
      data-level={level}
      data-tone={LEVEL_TONE[level]}
      aria-haspopup="dialog"
      aria-expanded={open}
      aria-label={name}
      title={`${name} · ${t(`privacy.level.${level}.summary`)}`}
      onClick={onClick}
    >
      <ShieldGlyph level={level} />
    </button>
  )
}

// The mark of a reason row: a tick (stays here), an arrow up and out (sends
// data out) or an exclamation mark (outside, or not known).
const MARK = {
  ok: ['M7.5 12.5l3 3 6-6.5'],
  out: ['M8.5 15.5l7-7', 'M10 8.5h5.5V14'],
  warn: ['M12 7.5v5.5', 'M12 16.5h.01'],
}
// eslint-disable-next-line no-unused-vars -- used as JSX
function MarkGlyph({ mark }) {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      {MARK[mark].map((d) => <path key={d} d={d} />)}
    </svg>
  )
}

// The privacy panel: the level with one sentence, then a row for each reason
// the server gave, each with a way to change it where there is one.
//
//   level     local, tools, remote or unknown (see utils/chatReach.js)
//   reasons   the reasons of the server's answer
//   phone     drawn in a bottom sheet: the sheet has the title and the close
//   onClose   closes the panel
//   onAction  (action) => void, for an action that is not a link
//   bodyRef   takes the focus when the panel opens
export function PrivacyPanel({ level, reasons = [], phone = false, onClose, onAction, isAdmin = false, bodyRef }) {
  const { t } = useTranslation('chat')
  const { t: tc } = useTranslation('common')
  const rows = reasons.map((r) => reasonView(r, t, { isAdmin }))
  const tone = LEVEL_TONE[level]
  return (
    <div ref={bodyRef} className="cx-pop cx-privacy-pop" data-sheet={phone || undefined} tabIndex={-1} data-testid="chat-privacy-panel" data-level={level}>
      <header className="cx-privacy-pop__head" data-tone={tone}>
        <span className="cx-privacy-pop__tile" aria-hidden="true"><ShieldGlyph level={level} /></span>
        <div className="cx-privacy-pop__intro">
          {!phone && <h2 className="cx-pop__title">{t(`privacy.level.${level}.label`)}</h2>}
          <p className="cx-privacy-pop__summary" data-testid="chat-privacy-summary">{t(`privacy.level.${level}.summary`)}</p>
        </div>
        {!phone && <Button variant="ghost" size="sm" icon="close" aria-label={tc('actions.close')} onClick={onClose} className="cx-pop__close" />}
      </header>
      {rows.length > 0 && (
        <ul className="cx-privacy-pop__list" data-testid="chat-privacy-reasons">
          {rows.map((row) => (
            <li key={row.key} className="cx-privacy-pop__row" data-mark={row.mark} data-testid="chat-privacy-reason">
              <span className="cx-privacy-pop__mark" aria-hidden="true"><MarkGlyph mark={row.mark} /></span>
              <span className="cx-privacy-pop__text">
                <span className="cx-privacy-pop__title">{row.title}</span>
                {row.detail && <span className="cx-privacy-pop__detail">{row.detail}</span>}
              </span>
              {row.action && (row.action.kind === 'link'
                ? <Link className="cx-privacy-pop__act" to={row.action.to} onClick={onClose}>{row.action.label}</Link>
                : <button type="button" className="cx-privacy-pop__act" onClick={() => onAction?.(row.action)}>{row.action.label}</button>)}
            </li>
          ))}
        </ul>
      )}
      <footer className="cx-pop__foot">
        <span>{t('privacy.updated')}</span>
        <a href={REACH_DOCS} target="_blank" rel="noreferrer" className="cx-pop__link">{t('privacy.howItWorks')}</a>
      </footer>
    </div>
  )
}
