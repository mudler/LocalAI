import { useEffect, useLayoutEffect, useRef, useState, useCallback } from 'react'
import { createPortal } from 'react-dom'

// Minimal popover: positions itself below-right of the trigger's bounding box,
// flips above when there isn't room below, closes on outside click or Escape,
// returns focus to the trigger. The surface (.popover in the kit's kit.css) is
// the one of the home model menu: radius, shadow, edge and entrance.
//
// Rendered through a portal on document.body: the popover is position:fixed and
// positioned from the trigger's viewport rect, so it must escape any ancestor
// that establishes a containing block (a row/card with a hover `transform`
// would otherwise re-anchor `position:fixed` to itself, throwing the menu to
// the wrong spot and making it unusable).
//
// Props:
//   anchor:    ref to the trigger DOMElement (required)
//   open:      boolean
//   onClose:   () => void
//   children:  popover body
//   ariaLabel: accessible label for the dialog
//   className: extra class, so a page can restyle the surface (for example as
//              a bottom sheet on a phone)
//   align:     'start' (default) puts the left edges together; 'end' puts the
//              right edges together, for a trigger at the right of a row
//   id:        an id for the surface, so the trigger can name it in
//              aria-controls
export default function Popover({ anchor, open, onClose, children, ariaLabel, className = '', align = 'start', id }) {
  const popoverRef = useRef(null)
  const wasOpenRef = useRef(open)
  const [pos, setPos] = useState({ top: 0, left: 0, flipped: false })

  // Compute position from the anchor's bounding box whenever we open or the
  // viewport changes. 240px is the minimum width we'll reserve; bigger content
  // grows naturally.
  const reposition = useCallback(() => {
    if (!anchor?.current) return
    const rect = anchor.current.getBoundingClientRect()
    const popoverHeight = popoverRef.current?.offsetHeight ?? 0
    const spaceBelow = window.innerHeight - rect.bottom
    const flipped = popoverHeight > spaceBelow - 16 && rect.top > popoverHeight
    const top = flipped ? rect.top - popoverHeight - 8 : rect.bottom + 8
    // Prefer left-aligned; clamp so we don't go off-screen right. The
    // popover measures its own width once it is drawn (312 before), so a wide
    // end-aligned one still lines up with the right edge of its trigger.
    const width = popoverRef.current?.offsetWidth || 312
    const left = align === 'end'
      ? Math.min(rect.right - width, window.innerWidth - width - 8)
      : Math.min(rect.left, window.innerWidth - width - 8)
    setPos({ top, left: Math.max(8, left), flipped })
  }, [anchor, align])

  // useLayoutEffect so we measure + place the popover before the browser
  // paints — otherwise it flashes at its initial {0,0} for a frame.
  useLayoutEffect(() => {
    if (!open) return
    reposition()
    window.addEventListener('resize', reposition)
    window.addEventListener('scroll', reposition, true)
    return () => {
      window.removeEventListener('resize', reposition)
      window.removeEventListener('scroll', reposition, true)
    }
  }, [open, reposition])

  // Close on outside click or Escape. Mousedown (not click) so the close
  // happens before a parent handler could re-trigger us.
  useEffect(() => {
    if (!open) return
    const onMouseDown = (e) => {
      if (popoverRef.current && !popoverRef.current.contains(e.target) && !anchor?.current?.contains(e.target)) {
        onClose()
      }
    }
    const onKey = (e) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('mousedown', onMouseDown)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', onMouseDown)
      document.removeEventListener('keydown', onKey)
    }
  }, [open, onClose, anchor])

  // Return focus only after an open popover closes. Running this on initial
  // mount makes every closed row menu contend for focus, and the final row
  // wins. If the close also opened a modal, let that modal keep focus.
  useEffect(() => {
    const wasOpen = wasOpenRef.current
    wasOpenRef.current = open
    if (open || !wasOpen || !anchor?.current) return undefined

    const raf = requestAnimationFrame(() => {
      const modals = document.querySelectorAll('[aria-modal="true"]')
      const topmostModal = modals[modals.length - 1]
      if (topmostModal?.contains(document.activeElement)) return
      anchor.current?.focus?.({ preventScroll: true })
    })
    return () => cancelAnimationFrame(raf)
  }, [open, anchor])

  if (!open) return null

  return createPortal(
    <div
      ref={popoverRef}
      id={id}
      role="dialog"
      aria-label={ariaLabel}
      className={`popover${pos.flipped ? ' popover--up' : ''}${className ? ` ${className}` : ''}`}
      style={{ top: pos.top, left: pos.left }}
    >
      {children}
    </div>,
    document.body
  )
}
