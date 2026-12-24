import { useEffect, useMemo, useRef, useState } from 'react'
import { useAuth } from '../../context/AuthContext'
import { useWellKnown } from '../../hooks/useWellKnown'
import { filesApi } from '../../utils/api'
import { pageBackgroundStyle } from '../../utils/wellKnown'
import './wellKnown.css'

// reducedMotion follows the prefers-reduced-motion setting of the system.
function useReducedMotion() {
  const query = '(prefers-reduced-motion: reduce)'
  const [reduced, setReduced] = useState(() => typeof window !== 'undefined' && !!window.matchMedia?.(query).matches)
  useEffect(() => {
    const mq = window.matchMedia?.(query)
    if (!mq) return undefined
    const on = () => setReduced(mq.matches)
    mq.addEventListener?.('change', on)
    return () => mq.removeEventListener?.('change', on)
  }, [])
  return reduced
}

// BackgroundVideo is the muted loop behind the page. It pauses while the tab
// is hidden. With reduced motion it does not play: it shows the poster, or the
// first frame that preload="metadata" loads.
function BackgroundVideo({ video, testId }) {
  const ref = useRef(null)
  const reduced = useReducedMotion()
  useEffect(() => {
    const el = ref.current
    if (!el) return undefined
    // React does not always set the muted attribute; autoplay needs it.
    el.muted = true
    const sync = () => {
      if (reduced || document.hidden) el.pause?.()
      else el.play?.()?.catch?.(() => {})
    }
    sync()
    document.addEventListener('visibilitychange', sync)
    return () => document.removeEventListener('visibilitychange', sync)
  }, [reduced, video.src])
  return (
    <video
      ref={ref}
      className={`bg-layer__video${video.fit === 'contain' ? ' bg-layer__video--contain' : ''}`}
      src={video.src}
      poster={video.poster}
      muted
      loop
      autoPlay={!reduced}
      playsInline
      preload={reduced && !video.poster ? 'metadata' : 'auto'}
      controls={false}
      disablePictureInPicture
      aria-hidden="true"
      tabIndex={-1}
      data-testid={`${testId}-video`}
    />
  )
}

// Only custom art needs the extra contrast panels around the chat transcript
// and composer. The default canvas follows the active palette directly.
export default function BackgroundLayer({ bgKey, testId }) {
  const { hasFeature } = useAuth()
  const on = !hasFeature || hasFeature('chats')
  const { doc } = useWellKnown('ui', { enabled: on })
  const value = on ? doc?.data?.[bgKey] : undefined
  const style = useMemo(
    () => pageBackgroundStyle(value, bgKey, (p) => filesApi.contentUrl(`/${p}`, true)),
    [value, bgKey],
  )
  if (!style.art && !style.theme && !style.texture) return null
  return (
    <div className={`bg-layer${style.art ? ' bg-layer--custom' : ''}`} aria-hidden="true" data-testid={style.art ? testId : `${testId}-canvas`}>
      <div className={`bg-layer__view${style.theme ? ' bg-layer--theme' : ''}`}>
        {style.art && <div className="bg-layer__art" style={style.art} data-testid={`${testId}-art`}>
          {style.video && <BackgroundVideo video={style.video} testId={testId} />}
        </div>}
        {style.scrim && <div className="bg-layer__scrim" style={style.scrim} data-testid={`${testId}-scrim`} />}
        {style.texture && <div className="bg-layer__grain" style={style.texture} />}
      </div>
    </div>
  )
}

