import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { preloadRoute } from '../router'
import {
  offerHandoff, peekHandoff, clearHandoff, handoffSeed, withHandoff, whenArrived, markArrived,
} from '../utils/composerHandoff'
import { localImageUrl } from '../utils/localUrl'
import { motionMode, reducedMotion, stagesOnPress } from '../utils/motion'
import {
  CHAT_LAYOUT, stageTarget, dockRecord, parseDockRecord, riseDistance, dockAndRise, offset, SEND_RING, SEND_ARROW,
} from '../utils/composerMotion'
import { readStored, writeStored } from '../utils/storage'
import { readSidebarCollapsed } from '../utils/sidebarState'
import '../components/home/motion.css'

// The move from Home to the chat a first message opens: "dock and rise". It
// starts at the press, not when the server has made the chat: Home shows the
// chat as it will open (the composer goes down to the dock, the message rises
// out of it as the first bubble, the rest of Home falls back), and the chat
// page then takes its place with nothing left to move. The request is sent
// in the same task as the press; no animation is waited for before it.
// Home uses useComposerDeparture, the chat page useComposerArrival;
// composerHandoff carries the message between them.
//
// How it moves (motionMode, utils/motion.js):
//   dock   a view transition at the press, from Home to Home's stage, with
//          the keyframes of utils/composerMotion.js on its groups; a second,
//          short one ('land') swaps the stage for the chat page
//   sweep  no View Transitions API: the stage cross-fades in with one sweep
//          of light along the edge of the composer (style sheet only), and
//          the chat page slides over what differs (flipFrom)
//   fade   less motion asked for: Home stays until the chat opens, then one
//          short cross-fade
//   none   less motion and no API: the chat replaces Home at once
// <html> has data-handoff while a part of it runs ('dock', 'land', 'sweep'
// or 'fade'); components/home/motion.css names the parts and stops the
// transitions that would move the layout under them.

export { motionMode }

const HANDOFF_MODES = ['dock', 'land', 'sweep', 'fade']
// The chat's setting that folds the sidebar while a conversation is open
// (pages/Chat.jsx).
const FOCUS_MODE_KEY = 'localai_chat_focus_mode'
// Where the dock was in the last chat a send opened (dockRecord).
const DOCK_KEY = 'home.dock'

// A duration token of theme.css in ms, for the Web Animations API.
function tokenMs(name, fallback) {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  const n = parseFloat(v)
  if (!Number.isFinite(n)) return fallback
  return v.endsWith('s') && !v.endsWith('ms') ? n * 1000 : n
}

function token(name, fallback) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback
}

function box(el) {
  const r = el?.getBoundingClientRect()
  return r ? { left: r.left, top: r.top, width: r.width, height: r.height } : null
}

function endHandoff() {
  const html = document.documentElement
  if (HANDOFF_MODES.includes(html.dataset.handoff)) delete html.dataset.handoff
}

function focusModeOn() {
  try { return window.localStorage.getItem(FOCUS_MODE_KEY) !== 'false' } catch { return true }
}

// What stageTarget needs of the page as it is now.
function stageEnv() {
  const main = document.querySelector('.main-content')?.getBoundingClientRect()
  const width = document.documentElement.clientWidth
  return {
    viewport: { width, height: window.innerHeight },
    main: main ? { left: main.left, right: main.right } : { left: 0, right: width },
    sidebar: {
      width: tokenMs('--sidebar-width', 240),
      collapsed: tokenMs('--sidebar-width-collapsed', 64),
      folds: focusModeOn() && !readSidebarCollapsed(),
    },
    column: tokenMs('--cx-width', CHAT_LAYOUT.column),
    remembered: parseDockRecord(readStored(DOCK_KEY)),
  }
}

// Puts the staged composer and bubble where the chat will have them. Both
// stay in the page's flow and are moved with a transform, measured after the
// stage is drawn, so no ancestor's box or scroll position matters.
function placeStage(page, target) {
  const set = (el, x, y) => {
    if (!el) return
    const r = el.getBoundingClientRect()
    el.style.setProperty('--stage-x', `${Math.round(x(r))}px`)
    el.style.setProperty('--stage-y', `${Math.round(y(r))}px`)
  }
  set(page.querySelector('.home-compose form.home-cmd'), r => target.left - r.left, r => target.bottom - r.height - r.top)
  set(page.querySelector('.home-stage'), r => target.left - r.left, r => target.top - r.top)
}

function clearStage(page) {
  if (!page) return
  page.style.removeProperty('--stage-w')
  for (const el of page.querySelectorAll('.home-compose form.home-cmd, .home-stage')) {
    el.style.removeProperty('--stage-x')
    el.style.removeProperty('--stage-y')
  }
}

// The press of Send: a ring leaves the button and the arrow goes and comes
// back. It plays on the composer as it travels.
function playSend(root, duration, easing) {
  const button = root?.querySelector('.home-send-btn')
  if (!button || typeof button.animate !== 'function') return
  try {
    button.animate(SEND_RING, { duration, easing, pseudoElement: '::before' })
    button.querySelector('.home-send-btn__glyph')?.animate(SEND_ARROW, { duration, easing })
  } catch { /* an engine without animations on pseudo-elements */ }
}

// The small shake of a composer whose message did not go: it says "not sent"
// where the eyes are, and the text stays in it.
const SHAKE = [
  { transform: 'translateX(0)' },
  { transform: 'translateX(-6px)' },
  { transform: 'translateX(5px)' },
  { transform: 'translateX(-3px)' },
  { transform: 'translateX(2px)' },
  { transform: 'translateX(0)' },
]

// What the chat shows of the files sent with the message: the name, the
// size, the type and, for an image, a local address of the copy the browser
// holds, so its thumbnail shows before the server has stored it.
function describeFiles(files) {
  return Promise.all((files || []).map(async (f) => {
    const image = (f.type || '').startsWith('image/')
    let url
    if (image && typeof Blob !== 'undefined' && f instanceof Blob) {
      try { url = await localImageUrl(f) } catch { url = undefined }
    }
    return { name: f.name, size: f.size || 0, type: f.type || '', url }
  }))
}

// Home's side. rootRef is the box around Home's composer.
//   depart    'stage' from Send until the chat opens or the send fails, when
//             Home shows the chat as it will open; 'out' when it only fades
//             (Live, which sends no message, and the modes with less
//             motion); 'back' while it comes back after a failure; ''
//             otherwise
//   stage     { text } while the message is shown as a bubble on Home, else
//             null (components/home/ComposerStage.jsx draws it)
//   begin(draft)   claims the send; false while one is in flight, so a second
//             Enter in the same frame does not send twice. draft is { text }
//             of the message that goes; without one Home only fades
//   handOff(handoff, go)   leaves the hand-off and runs go (clears the draft
//             and opens the chat) inside the transition
//   fail()    brings Home back, shakes the composer and focuses it again
export function useComposerDeparture(rootRef) {
  const [depart, setDepart] = useState('')
  const [stage, setStage] = useState(null)
  const busyRef = useRef(false)
  const backRef = useRef(null)
  const modeRef = useRef('')
  // The view transition of the press, and a promise that ends with it.
  const dockRef = useRef(null)
  const stagedRef = useRef(Promise.resolve())
  useEffect(() => () => {
    clearTimeout(backRef.current)
    // Home closes when the chat opens; a send that never got there must not
    // leave the page marked.
    if (document.documentElement.dataset.handoff === 'dock') endHandoff()
  }, [])

  // Shows Home as the chat will open, from the mode's first frame. It reads
  // the page first and writes after, so the layout is worked out once.
  const enterStage = useCallback((mode, draft, root, page, card) => {
    const html = document.documentElement
    const settle = tokenMs('--dur-settle', 420)
    const timing = {
      settle,
      back: tokenMs('--dk-dur-2', 200),
      swap: tokenMs('--dur-instant', 90),
      out: token('--ease-out', 'ease-out'),
      strong: token('--ease-out-strong', 'ease-out'),
    }
    const press = token('--dk-ease-out', 'ease-out')
    const fade = tokenMs('--dur-base', 200)
    const from = box(card)
    const target = stageTarget(stageEnv())
    const less = reducedMotion()

    page.style.setProperty('--stage-w', `${Math.round(target.width)}px`)
    html.dataset.handoff = mode
    if (!less) playSend(root, settle, press)
    const show = () => {
      flushSync(() => {
        setStage({ text: draft.text || '' })
        setDepart('stage')
      })
      placeStage(page, target)
    }
    if (mode === 'sweep') {
      show()
      stagedRef.current = new Promise(r => setTimeout(r, fade))
      return
    }
    let vt
    try {
      vt = document.startViewTransition(show)
    } catch {
      show()
      return
    }
    dockRef.current = vt
    vt.ready.then(() => {
      const rise = riseDistance(from.top, box(page.querySelector('.home-stage__bubble')))
      for (const m of dockAndRise({ ...timing, rise })) html.animate(m.frames, { ...m.options, pseudoElement: m.pseudo })
    }).catch(() => { /* skipped: the stage is drawn at once */ })
    stagedRef.current = vt.finished.catch(() => {})
  }, [])

  const begin = useCallback((draft) => {
    if (busyRef.current) return false
    busyRef.current = true
    clearTimeout(backRef.current)
    // The chat page is a separate chunk: fetch it while the message goes.
    preloadRoute('/app/chats')
    const mode = motionMode()
    modeRef.current = mode
    dockRef.current = null
    stagedRef.current = Promise.resolve()
    const root = rootRef.current
    const page = root?.closest('.home-page')
    const card = root?.querySelector('form.home-cmd')
    if (!draft || !stagesOnPress(mode) || !page || !card) {
      setDepart('out')
      return true
    }
    // The request goes first. The caller sends it in the task that called
    // begin; the stage, which measures the page and starts the animations,
    // waits for that code to give way, and still starts before the next frame.
    queueMicrotask(() => { if (busyRef.current) enterStage(mode, draft, root, page, card) })
    return true
  }, [rootRef, enterStage])

  const fail = useCallback(() => {
    busyRef.current = false
    dockRef.current?.skipTransition()
    dockRef.current = null
    endHandoff()
    const root = rootRef.current
    clearStage(root?.closest('.home-page'))
    setStage(null)
    setDepart('back')
    backRef.current = setTimeout(() => setDepart(''), tokenMs('--dur-base', 200))
    const card = root?.querySelector('form.home-cmd')
    if (card && !reducedMotion() && typeof card.animate === 'function') {
      card.animate(SHAKE, { duration: tokenMs('--dur-slow', 280), easing: token('--ease-out', 'ease-out') })
    }
    root?.querySelector('textarea')?.focus()
  }, [rootRef])

  const handOff = useCallback(async (handoff, go) => {
    const root = rootRef.current
    const mode = modeRef.current || motionMode()
    const files = await describeFiles(handoff.files)
    // The dock is not cut short: the chat opens when the composer has landed.
    await stagedRef.current
    if (!busyRef.current) return
    const bubble = root?.closest('.home-page')?.querySelector('.home-stage__bubble')
    offerHandoff({
      ...handoff,
      files,
      mode,
      from: { composer: box(root?.querySelector('form.home-cmd')), text: box(bubble || root?.querySelector('.home-textarea')) },
    })
    const html = document.documentElement
    const id = handoff.chat.id
    if (mode === 'dock' || mode === 'fade') {
      html.dataset.handoff = mode === 'dock' ? 'land' : 'fade'
      let vt
      try {
        vt = document.startViewTransition(async () => {
          go()
          await whenArrived(id)
        })
      } catch {
        endHandoff()
        go()
        return
      }
      // A click while it lands finishes it at once; typing does not, the
      // composer already has the focus.
      const skip = () => vt.skipTransition()
      document.addEventListener('pointerdown', skip, { once: true, capture: true })
      vt.finished.finally(() => {
        document.removeEventListener('pointerdown', skip, { capture: true })
        endHandoff()
      })
      return
    }
    // sweep keeps data-handoff until the chat page has slid what differs
    // (flipFrom); a chat page that never draws must not keep it for good.
    if (mode === 'sweep') setTimeout(endHandoff, 2000)
    go()
  }, [rootRef])

  return { depart, stage, begin, fail, handOff }
}

// Slides the parts that are not where Home showed them to their place in the
// chat (FLIP: measure, invert, play), with transform only. With a stage that
// guessed right nothing moves.
function flipFrom(from, page) {
  const duration = tokenMs('--dur-glide', 360)
  const easing = token('--ease-out-strong', 'ease-out')
  const moves = []
  const slide = (el, rect) => {
    if (!el || !rect || typeof el.animate !== 'function') return
    const d = offset(rect, el.getBoundingClientRect())
    if (d) moves.push(el.animate([{ transform: `translate(${d.dx}px, ${d.dy}px)` }, { transform: 'none' }], { duration, easing }))
  }
  slide(page?.querySelector('.cx-dock form.home-cmd'), from?.composer)
  slide(page?.querySelector('.cx-msg[data-handoff] .cx-bubble'), from?.text)
  // The mark stays while the chat's chrome fades in: the rises it holds back
  // would start again if it went in the first frame.
  const chrome = new Promise(r => setTimeout(r, tokenMs('--dur-slow', 280)))
  Promise.allSettled([chrome, ...moves.map(m => m.finished)]).then(endHandoff)
}

// Keeps where the dock and the first bubble are, for the stage of the next
// send at this window size.
function rememberDock(page) {
  const main = document.querySelector('.main-content')?.getBoundingClientRect()
  const record = dockRecord({
    viewport: { width: document.documentElement.clientWidth, height: window.innerHeight },
    mainLeft: main ? main.left : 0,
    composer: box(page?.querySelector('.cx-dock form.home-cmd')),
    bubble: box(page?.querySelector('.cx-msg[data-handoff] .cx-bubble')),
  })
  if (record) writeStored(DOCK_KEY, JSON.stringify(record))
}

// The chat page's side, called before useServerChat.
//   handoff    the hand-off of this chat, or null (any other way in)
//   seed       what useServerChat starts from
//   messages(list, activeId)   the transcript with the handed-off message
//   pageRef    the chat page's root, for the fallback slide
// On the first commit it focuses the composer, slides what the stage of a
// browser without view transitions had elsewhere, and tells Home the chat is
// drawn.
export function useComposerArrival(routeId, { textareaRef, pageRef }) {
  const [handoff] = useState(() => peekHandoff(routeId))
  const seed = useMemo(() => handoffSeed(handoff), [handoff])

  useLayoutEffect(() => {
    if (!handoff) return
    textareaRef.current?.focus({ preventScroll: true })
    if (handoff.mode !== 'sweep') return undefined
    // Measured in the next frame, before it is painted: the layout effects of
    // this commit (focus mode folding the sidebar) have moved the page by then.
    const frame = requestAnimationFrame(() => flipFrom(handoff.from, pageRef.current))
    return () => cancelAnimationFrame(frame)
  // Runs once: the hand-off is the first render's.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    if (!handoff) return undefined
    const id = handoff.chat.id
    clearHandoff(id)
    // The passive effects of this commit (focus mode folding the sidebar)
    // have run; let React apply what they set before the capture.
    const timer = setTimeout(() => {
      rememberDock(pageRef.current)
      markArrived(id)
    }, 16)
    return () => clearTimeout(timer)
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const messages = useCallback((list, activeId) => withHandoff(list, handoff, activeId), [handoff])
  return { handoff, seed, messages }
}
