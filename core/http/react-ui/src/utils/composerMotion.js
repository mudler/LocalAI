// SPDX-License-Identifier: MIT
// The geometry and the keyframes of "dock and rise", the move of a first
// message from Home into its new chat (hooks/useComposerTransition.js). No
// DOM here: the hook measures and plays, this file decides.
//
// At the press Home shows the chat as it will open: the composer at the dock,
// the message as the first bubble. The chat does not exist yet, so where the
// dock and the bubble are is worked out from the chat page's layout
// (pages/chat.css), or taken from the last chat the browser opened at this
// window size. When the chat opens, what differs is slid over (the view
// transition of the landing, or flipFrom).

// The chat page's own numbers: the header, the thread's top padding, the
// dock's side and bottom padding and the status line under the composer.
export const CHAT_LAYOUT = { header: 56, threadTop: 8, gutter: 24, dockBottom: 10, foot: 24, column: 760 }
// At this width and under, the chat page has smaller paddings.
const PHONE = { max: 760, gutter: 12, dockBottom: 8 }

// Where the dock's composer and the first bubble will be, in viewport pixels:
//   { left, width }  the column of the thread and of the composer
//   bottom           the bottom edge of the composer
//   top              the top edge of the first bubble
// env:
//   viewport  { width, height }
//   main      { left, right } of the content beside the sidebar, as it is now
//   sidebar   { width, collapsed, folds }: its two widths, and whether the
//             chat folds it (focus mode) while it is open now
//   column    the width of the thread (--cx-width)
//   remembered  what rememberDock kept, or null
export function stageTarget({ viewport, main, sidebar = {}, column = CHAT_LAYOUT.column, remembered = null }) {
  const folds = Boolean(sidebar.folds) && Math.abs(main.left - sidebar.width) < 1
  const mainLeft = folds ? sidebar.collapsed : main.left
  if (remembered && remembered.vw === viewport.width && remembered.vh === viewport.height && remembered.mainLeft === mainLeft) {
    return { left: remembered.left, width: remembered.width, bottom: remembered.bottom, top: remembered.top }
  }
  const phone = viewport.width <= PHONE.max
  const gutter = phone ? PHONE.gutter : CHAT_LAYOUT.gutter
  const room = Math.max(0, main.right - mainLeft)
  const width = Math.max(0, Math.min(column, room - 2 * gutter))
  return {
    left: mainLeft + (room - width) / 2,
    width,
    bottom: viewport.height - (phone ? PHONE.dockBottom : CHAT_LAYOUT.dockBottom) - CHAT_LAYOUT.foot,
    top: CHAT_LAYOUT.header + CHAT_LAYOUT.threadTop,
  }
}

// What the chat page measured once it was drawn, for the next send at the
// same window size: { vw, vh, mainLeft, left, width, bottom, top }.
export function dockRecord({ viewport, mainLeft, composer, bubble }) {
  if (!composer || composer.width <= 0) return null
  return {
    vw: viewport.width,
    vh: viewport.height,
    mainLeft,
    left: composer.left,
    width: composer.width,
    bottom: composer.top + composer.height,
    top: bubble ? bubble.top : CHAT_LAYOUT.header + CHAT_LAYOUT.threadTop,
  }
}

export function parseDockRecord(text) {
  try {
    const r = JSON.parse(text)
    const ok = r && ['vw', 'vh', 'mainLeft', 'left', 'width', 'bottom', 'top'].every(k => Number.isFinite(r[k]))
    return ok ? r : null
  } catch { return null }
}

// How far below its place the bubble starts: just inside the top of the
// composer it leaves, as that composer stood on Home.
export function riseDistance(composerTop, bubble) {
  if (!bubble) return 0
  return Math.max(0, composerTop - (bubble.top + bubble.height) + 36)
}

// The animations of the view transition that docks the composer, as
// { pseudo, frames, options } for Element.animate on <html>. The composer's
// own travel is the browser's group animation; its duration and easing are in
// the style sheet (components/home/motion.css).
//   rise     riseDistance()
//   settle   the whole move, ms (--dur-settle)
//   back     Home falling back, ms (--dk-dur-2)
//   swap     the old card giving way to the new one, ms (--dur-instant)
//   out, strong   easings (--ease-out, --ease-out-strong)
export function dockAndRise({ rise = 0, settle = 420, back = 200, swap = 90, out = 'ease-out', strong = 'ease-out' } = {}) {
  const both = { fill: 'both' }
  return [
    {
      pseudo: '::view-transition-old(handoff-home)',
      frames: [
        { opacity: 1, transform: 'none', filter: 'blur(0)' },
        { opacity: 0, transform: 'scale(.985)', filter: 'blur(6px)' },
      ],
      options: { ...both, duration: back, easing: out },
    },
    {
      pseudo: '::view-transition-new(handoff-home)',
      frames: [{ opacity: 0 }, { opacity: 1 }],
      options: { ...both, duration: back, easing: out },
    },
    {
      pseudo: '::view-transition-old(handoff-composer)',
      frames: [{ opacity: 1 }, { opacity: 0 }],
      options: { ...both, duration: swap, easing: out },
    },
    {
      pseudo: '::view-transition-new(handoff-composer)',
      frames: [{ opacity: 0 }, { opacity: 1, offset: 0.2 }, { opacity: 1 }],
      options: { ...both, duration: settle, easing: 'linear' },
    },
    {
      pseudo: '::view-transition-new(handoff-text)',
      frames: [
        { transform: `translateY(${Math.round(rise)}px) scale(.9)`, opacity: 0 },
        { opacity: 1, offset: 0.3 },
        { transform: 'none', opacity: 1 },
      ],
      options: { ...both, duration: settle, easing: strong },
    },
  ]
}

// Send, as it is pressed: a ring leaves the button and the arrow goes out and
// comes back. Frames for Element.animate; transform and opacity only.
export const SEND_RING = [
  { opacity: 0.5, transform: 'scale(1)' },
  { opacity: 0, transform: 'scale(1.35, 1.7)' },
]
export const SEND_ARROW = [
  { transform: 'none', opacity: 1 },
  { transform: 'translate(-9px, 5px)', opacity: 0, offset: 0.45 },
  { transform: 'translate(8px, -5px)', opacity: 0, offset: 0.46 },
  { transform: 'none', opacity: 1 },
]

// Whether a part that landed is far enough from where it was shown to be
// worth sliding (flipFrom).
export function offset(from, to) {
  if (!from || !to) return null
  const dx = from.left - to.left
  const dy = from.top - to.top
  return Math.abs(dx) < 1 && Math.abs(dy) < 1 ? null : { dx, dy }
}
