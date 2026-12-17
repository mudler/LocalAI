// SPDX-License-Identifier: MIT
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { reducedMotion } from '../utils/motion'
import Icon from './Icon'
import './page-loading.css'

// Suspense and page-level loading branches unmount as soon as the content is
// ready. Fade a non-interactive copy of just the drawing over the new content,
// preserving even a partially drawn arrow. Never hold up the response.
function fadeDrawing(svg) {
  if (!svg || reducedMotion() || !svg.animate) return
  const { left, top, width, height } = svg.getBoundingClientRect()
  if (!width || !height) return
  const copy = svg.cloneNode(true)
  copy.classList.add('request-map--leaving')
  Object.assign(copy.style, { left: left + 'px', top: top + 'px', width: width + 'px', height: height + 'px' })
  document.body.append(copy)
  const frames = svg.getAnimations({ subtree: true })
  copy.getAnimations({ subtree: true }).forEach((animation, i) => {
    animation.pause()
    animation.currentTime = frames[i]?.currentTime ?? 0
  })
  const fade = copy.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 100, easing: 'ease-out' })
  fade.onfinish = fade.oncancel = () => copy.remove()
}

function RequestMap({ phase, t }) {
  const ref = useRef(null)
  useLayoutEffect(() => {
    const drawing = ref.current
    // Strict Mode can mount and clean up before the first paint.
    let painted = false
    const frame = requestAnimationFrame(() => { painted = true })
    return () => {
      cancelAnimationFrame(frame)
      if (painted) fadeDrawing(drawing)
    }
  }, [])
  return (
    <svg ref={ref} className="request-map" data-phase={phase} viewBox="0 0 364 208" aria-hidden="true">
      <g className="request-map__browser">
        <circle cx="54" cy="106" r="43" />
        <Icon name="monitor" x="40" y="79" width="28" height="28" />
        <text x="54" y="125">{t('pageLoad.browser', 'Browser')}</text>
      </g>
      <g className="request-map__ask">
        <path className="request-map__line" pathLength="1" d="M54 63 Q128 -8 210 64" />
        <path className="request-map__tip" d="M200 63 L211 65 208 54" />
        <text x="130" y="18">{t('pageLoad.asks', 'Asks')}</text>
      </g>
      <g className="request-map__server">
        <rect x="190" y="65" width="82" height="82" rx="13" />
        <Icon name="brain" x="217" y="79" width="28" height="28" />
        <text x="231" y="125">LocalAI</text>
      </g>
      {phase === 'waiting' && <>
        <g className="request-map__think">
          <path d="M231 65 C231 4 360 42 273 106 M278 96 L273 106 284 105" />
          <text x="294" y="27">{t('pageLoad.thinks', 'Thinks')}</text>
        </g>
        <g className="request-map__reply">
          <path strokeDasharray="5 6" d="M231 147 Q155 216 72 146" />
          <path d="M82 146 L72 146 75 156" />
          <text x="152" y="201">{t('pageLoad.responds', 'Responds')}</text>
        </g>
      </>}
    </svg>
  )
}

export default function PageLoading({ connecting = false, failed = false, label, testId, className = '' }) {
  // The boot screen can appear before the common translations arrive.
  const { t: translate, ready } = useTranslation('common', { useSuspense: false })
  const t = ready ? translate : (_, fallback) => fallback
  const [visible, setVisible] = useState(false)
  const [offline, setOffline] = useState(() => globalThis.navigator?.onLine === false)
  useEffect(() => {
    const update = () => setOffline(!navigator.onLine)
    const timer = setTimeout(() => setVisible(true), 200)
    window.addEventListener('online', update)
    window.addEventListener('offline', update)
    return () => {
      clearTimeout(timer)
      window.removeEventListener('online', update)
      window.removeEventListener('offline', update)
    }
  }, [])
  const phase = failed ? 'failed' : connecting || offline ? 'connecting' : 'waiting'
  const status = phase === 'connecting' ? t('pageLoad.connecting', 'Connecting to LocalAI')
    : label || t('pageLoad.waiting', 'Waiting for LocalAI')
  return (
    <div className={`page-loading ${className}`} data-testid={testId} role={failed ? undefined : 'status'}
      aria-busy={!failed} aria-label={failed ? undefined : status}>
      {(visible || failed) && <RequestMap phase={phase} t={t} />}
    </div>
  )
}
