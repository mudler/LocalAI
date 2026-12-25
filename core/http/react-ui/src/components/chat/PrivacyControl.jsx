import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../context/AuthContext'
import { usePhone } from '../../hooks/useSwarm'
// eslint-disable-next-line no-unused-vars -- used as JSX
import Popover from '../Popover'
// eslint-disable-next-line no-unused-vars -- used as JSX
import { SidePane } from '../ui'
// eslint-disable-next-line no-unused-vars -- used as JSX
import { PrivacyButton, PrivacyPanel, PrivacyPill } from './PrivacyShield'

const SHEET_QUERY = '(max-width: 639px)'

// The shield of a privacy level with its panel: a popover over the shield, a
// bottom sheet on a phone. The chat footer draws it as a pill with the level
// in words; the composer of Home draws it as an icon button.
//
//   variant   'pill' (default) or 'icon'
//   level     the level to show, or null to draw nothing
//   reasons   the reasons of the server's answer
//   open      the panel is open; setOpen changes it
//   onAction  (action) => void, for the actions that change the chat
export default function PrivacyControl({ level, reasons = [], open, setOpen, onAction, variant = 'pill' }) {
  const { t } = useTranslation('chat')
  const { isAdmin } = useAuth()
  const phone = usePhone(SHEET_QUERY)
  const anchor = useRef(null)
  const bodyRef = useRef(null)

  // Escape closes the panel and nothing else: the page stops a running turn
  // on Escape, so the key is marked as used before it gets there.
  useEffect(() => {
    if (!open) return undefined
    const onKey = (e) => { if (e.key === 'Escape') e.preventDefault() }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  }, [open])
  // The panel takes focus when it opens, so Tab and Escape work from there.
  useEffect(() => {
    if (!open || phone) return undefined
    const raf = requestAnimationFrame(() => bodyRef.current?.focus({ preventScroll: true }))
    return () => cancelAnimationFrame(raf)
  }, [open, phone])

  if (!level) return null
  const title = t(`privacy.level.${level}.label`)
  const panel = (
    <PrivacyPanel
      level={level}
      reasons={reasons}
      phone={phone}
      isAdmin={isAdmin}
      bodyRef={bodyRef}
      onClose={() => setOpen(false)}
      // The action runs once the closed panel has given focus back to the
      // shield: a picker opened before that would lose it at once.
      onAction={(action) => { setOpen(false); requestAnimationFrame(() => requestAnimationFrame(() => onAction?.(action))) }}
    />
  )
  return (
    <>
      {variant === 'icon'
        ? <PrivacyButton level={level} open={open} buttonRef={anchor} onClick={() => setOpen(!open)} />
        : <PrivacyPill level={level} open={open} buttonRef={anchor} onClick={() => setOpen(!open)} />}
      {phone
        ? <SidePane open={open} title={title} onClose={() => setOpen(false)} className="cx-pop-sheet" testId="chat-privacy-sheet">{panel}</SidePane>
        : <Popover anchor={anchor} open={open} onClose={() => setOpen(false)} ariaLabel={title} className="cx-pop-surface">{panel}</Popover>}
    </>
  )
}
