// SPDX-License-Identifier: MIT
export const motionPreference = () => globalThis.matchMedia?.('(prefers-reduced-motion: reduce)')

// Leaving the viewport suspends work without changing Play or Spin. A request
// for less motion stops autoplay until the person chooses to play again.
export function observePreview(canvas, visible, pause) {
  const preference = motionPreference()
  const change = () => { if (preference.matches) pause() }
  preference?.addEventListener?.('change', change)
  const observer = typeof IntersectionObserver !== 'undefined'
    ? new IntersectionObserver(([entry]) => visible(entry.isIntersecting))
    : null
  observer?.observe(canvas)
  return () => {
    preference?.removeEventListener?.('change', change)
    observer?.disconnect()
  }
}
