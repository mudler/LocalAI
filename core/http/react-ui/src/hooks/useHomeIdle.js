import { useEffect, useRef, useState } from 'react'
import { reducedMotion } from '../utils/motion'
import { idleState, promptCycle, nextPrompt, cycles, IDLE_RESUME_MS, IDLE_CYCLE_MS } from '../utils/homeIdle'
import '../components/home/motion.css'

// The mark of Home going up two pixels and back; one breath there and back.
const FLOAT = [{ transform: 'none' }, { transform: 'translateY(-2px)' }]

function tokenMs(name, fallback) {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  const n = parseFloat(v)
  if (!Number.isFinite(n)) return fallback
  return v.endsWith('s') && !v.endsWith('ms') ? n * 1000 : n
}

// The idle life of Home: the edge of the composer breathes, the mark floats
// and the empty box goes through example prompts (utils/homeIdle.js says
// when). rootRef is the box around Home's composer.
//   base       the box's own hint; without one the box keeps what it shows
//   examples   the example prompts that follow it
//   text       what the box holds; a change of it counts as typing
//   hasText    the box holds text or files
//   departing  a message is leaving (useComposerDeparture)
// It marks the page with data-idle ('on' or 'paused') for the style sheet
// (components/home/motion.css) and gives back the hint to show, or undefined
// when the box keeps its own.
export function useHomeIdle(rootRef, { base = '', examples = [], text = '', hasText = false, departing = false } = {}) {
  const [index, setIndex] = useState(0)
  const [typing, setTyping] = useState(false)
  const [hidden, setHidden] = useState(() => typeof document !== 'undefined' && document.hidden)
  const [reduced, setReduced] = useState(reducedMotion)
  const state = idleState({ reduced, hidden, typing, hasText, departing })
  const prompts = base ? promptCycle(base, examples) : []
  const count = prompts.length

  useEffect(() => {
    const onVisible = () => setHidden(document.hidden)
    document.addEventListener('visibilitychange', onVisible)
    const query = window.matchMedia?.('(prefers-reduced-motion: reduce)')
    const onMotion = () => setReduced(reducedMotion())
    query?.addEventListener?.('change', onMotion)
    return () => {
      document.removeEventListener('visibilitychange', onVisible)
      query?.removeEventListener?.('change', onMotion)
    }
  }, [])

  // A change of the text stops everything; it starts again a while after the
  // last one, if the box is empty by then (hasText keeps it still otherwise).
  // The text comes from the page's state, not from a listener on the box: a
  // state change made inside the browser's input event is rendered before
  // React has read the new value, which drops the key.
  const seenRef = useRef(text)
  useEffect(() => {
    if (seenRef.current === text) return undefined
    seenRef.current = text
    setTyping(true)
    const timer = setTimeout(() => setTyping(false), IDLE_RESUME_MS)
    return () => clearTimeout(timer)
  }, [text])

  useEffect(() => {
    const page = rootRef.current?.closest('.home-page')
    if (!page) return undefined
    if (state === 'off') delete page.dataset.idle
    else page.dataset.idle = state
    return () => { delete page.dataset.idle }
  }, [rootRef, state])

  // The mark floats while the page is idle and stands where it is otherwise.
  const floatRef = useRef(null)
  useEffect(() => {
    if (state === 'off') {
      floatRef.current?.cancel()
      floatRef.current = null
      return
    }
    if (!floatRef.current) {
      const mark = rootRef.current?.closest('.home-page')?.querySelector('.home-brand__mark')
      if (!mark || typeof mark.animate !== 'function') return
      floatRef.current = mark.animate(FLOAT, {
        duration: tokenMs('--dur-breath', 7000) / 2,
        direction: 'alternate',
        iterations: Infinity,
        easing: 'ease-in-out',
      })
    }
    if (state === 'on') floatRef.current.play()
    else floatRef.current.pause()
  }, [rootRef, state])
  useEffect(() => () => floatRef.current?.cancel(), [])

  // The hint fades out, changes, and fades in (data-hint on the box).
  const moving = cycles(state, count)
  useEffect(() => {
    const root = rootRef.current
    if (!moving || !root) return undefined
    let swap = 0
    const every = setInterval(() => {
      root.dataset.hint = 'out'
      swap = setTimeout(() => {
        setIndex(i => nextPrompt(i, count))
        delete root.dataset.hint
      }, tokenMs('--dk-dur-2', 200))
    }, IDLE_CYCLE_MS)
    return () => {
      clearInterval(every)
      clearTimeout(swap)
      delete root.dataset.hint
    }
  }, [rootRef, moving, count])

  return { state, placeholder: count > 1 ? prompts[index % count] : undefined }
}
