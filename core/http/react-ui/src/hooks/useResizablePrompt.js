import { useEffect } from 'react'
import { readStored, writeStored } from '../utils/storage.js'

// The prompt box grows with the user, not with the model: its height is a
// personal preference (long prompts, system instructions, touch screens), so
// the chosen height is kept in localStorage like the other small UI choices
// and restored on the next visit. The composer CSS makes the textarea
// vertically resizable, and the browsers report every change of the box height
// (a pointer, touch or keyboard resize) with a ResizeObserver.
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

// Watches the height of the box with `ref` and keeps the height the user drags
// it to. Only a change that comes from a resize (the box differs from what the
// rows attribute asks for) is stored, so typing never writes to the store.
export function usePromptResize(ref) {
  useEffect(() => {
    const el = ref?.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    // The height the rows attribute asks for: the browser keeps it in step
    // with the box while nothing is dragged.
    let auto = el.getBoundingClientRect().height
    const ro = new ResizeObserver(() => {
      const h = el.getBoundingClientRect().height
      if (Math.abs(h - auto) > 1) {
        // The box moved away from the automatic height: the user is dragging.
        rememberPromptHeight(`${h}px`)
        auto = h
      }
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref])
}