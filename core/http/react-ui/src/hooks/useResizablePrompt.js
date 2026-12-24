import { useEffect } from 'react'
import { readStored, writeStored } from '../utils/storage.js'

// The prompt box grows with the user, not with the model: its height is a
// personal preference (long prompts, system instructions, touch screens), so
// the chosen height is kept in localStorage like the other small UI choices
// and restored on the next visit. The composer CSS makes the textarea
// vertically resizable, and a ResizeObserver reports when the box changes size.
//
// The store holds only heights the box can actually show: a drag below the
// CSS minimum is kept at the minimum, and a drag to the maximum (60vh, set by
// the CSS) is kept as the dragged value; the CSS clamps it again at render if
// the window is smaller.
const KEY = 'ui.composerHeight'
const MIN_PX = 52

export function rememberPromptHeight(height) {
  const px = parseFloat(height)
  if (!Number.isFinite(px) || px <= 0) return
  writeStored(KEY, `${Math.round(Math.max(px, MIN_PX))}px`)
}

export function promptHeight() {
  const stored = readStored(KEY)
  const px = parseFloat(stored)
  return Number.isFinite(px) && px > 0 ? `${Math.round(px)}px` : null
}

// The inline style of a resizable prompt textarea: the height the user chose
// last time, if there is one. The CSS min- and max-height clamp it.
export function promptHeightStyle() {
  const h = promptHeight()
  return h ? { height: h } : {}
}

// Watches the box with `ref` and keeps the height the user drags it to. The
// resize handle writes the inline height, so only a change of that is stored.
// The box also changes size on its own (a different min-height on an empty
// conversation or in the dock, a larger font on a small screen), and those
// layout changes are not a choice of the user.
export function usePromptResize(ref) {
  useEffect(() => {
    const el = ref?.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    // The restored height, if any, is already set here.
    let last = el.style.height
    const ro = new ResizeObserver(() => {
      const h = el.style.height
      if (h === last) return
      last = h
      rememberPromptHeight(h)
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref])
}
