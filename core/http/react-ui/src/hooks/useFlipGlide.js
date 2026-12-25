import { useCallback, useLayoutEffect, useRef } from 'react'
import { reducedMotion } from '../utils/motion'

// A glide for parts of a page that change places when a layout changes (FLIP:
// first, last, invert, play). Mark each part with data-flip="<key>"; the key is
// what is matched before and after, so two different elements with one key
// (a card of the strip, then a row of the list) glide as one.
//
//   const { capture } = useFlipGlide(rootRef, signature)
//
// Call capture() right before the change that moves things. When `signature`
// changes on the next render, every marked part that had a place before and has
// one now glides from the old place to the new one: transform only, the
// duration and easing of the motion tokens. A part inside another part that
// glides is carried by it, not moved twice. Reduced motion: no glide. A change
// of `signature` without capture() (the file changed elsewhere) is not animated.
const DURATION_FALLBACK = 220

function tokenMs(name, fallback) {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  const n = parseFloat(v)
  if (!Number.isFinite(n)) return fallback
  return v.endsWith('s') && !v.endsWith('ms') ? n * 1000 : n
}

function places(root) {
  const out = new Map()
  root.querySelectorAll('[data-flip]').forEach((el) => {
    const r = el.getBoundingClientRect()
    out.set(el.dataset.flip, { left: r.left, top: r.top })
  })
  return out
}

export function useFlipGlide(rootRef, signature) {
  const before = useRef(null)
  const capture = useCallback(() => {
    const root = rootRef.current
    before.current = root && !reducedMotion() ? places(root) : null
  }, [rootRef])

  useLayoutEffect(() => {
    const first = before.current
    before.current = null
    const root = rootRef.current
    if (!first || !root || reducedMotion()) return
    const duration = tokenMs('--dk-dur-2', DURATION_FALLBACK)
    const easing = getComputedStyle(document.documentElement).getPropertyValue('--dk-ease-out').trim() || 'ease-out'
    const moved = new Map()
    const els = Array.from(root.querySelectorAll('[data-flip]'))
    for (const el of els) {
      const a = first.get(el.dataset.flip)
      if (!a) continue
      const b = el.getBoundingClientRect()
      moved.set(el, { dx: a.left - b.left, dy: a.top - b.top })
    }
    for (const el of els) {
      const d = moved.get(el)
      if (!d || typeof el.animate !== 'function') continue
      const parent = el.parentElement?.closest('[data-flip]')
      const p = parent ? moved.get(parent) : null
      const dx = d.dx - (p?.dx || 0)
      const dy = d.dy - (p?.dy || 0)
      if (Math.abs(dx) < 1 && Math.abs(dy) < 1) continue
      el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], { duration, easing })
    }
  // Only a change of the signature plays what capture() recorded.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [signature])

  return { capture }
}
