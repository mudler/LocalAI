/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { filesApi } from '../../utils/api'
import { pageBackgroundStyle } from '../../utils/wellKnown'
import { FADE_MS } from '../../utils/backgroundPicker'
import { useReducedMotion } from '../../hooks/useReducedMotion'

// The layers of one background, drawn as Home draws them: the art (colour,
// gradient, picture or the first frame of a video), the veil and the grain.
// `poster` is a picture to show for a video before it has a frame of its own.
function Layers({ style, poster, fade }) {
  return (
    <div className={`bgx-mini__layers${style.theme ? ' bg-layer--theme' : ''}${fade ? ' bgx-fadein' : ''}`}>
      {style.art && (
        <div className="bg-layer__art" style={style.art}>
          {style.video && <video className={`bg-layer__video${style.video.fit === 'contain' ? ' bg-layer__video--contain' : ''}`} src={style.video.src} poster={style.video.poster || poster} muted playsInline preload="metadata" tabIndex={-1} />}
        </div>
      )}
      {style.scrim && <div className="bg-layer__scrim" style={style.scrim} />}
      {style.texture && <div className="bg-layer__grain" style={style.texture} />}
    </div>
  )
}

// BackgroundPreview is a small Home with a background behind it, for the
// picker sheet and for the card of the field. `sourceKey` names the choice
// (a file, a colour, the theme): when it changes the new background fades in
// over the old one in 220 ms, and with reduced motion it swaps at once. A
// change of intensity or blur is not a new source and never fades.
export default function BackgroundPreview({ value, bgKey, sourceKey, poster, size = 'big', testId }) {
  const { t } = useTranslation('workspace')
  const reduced = useReducedMotion()
  const style = useMemo(() => pageBackgroundStyle(value, bgKey, (p) => filesApi.contentUrl(`/${p}`, true)), [value, bgKey])
  const last = useRef({ key: sourceKey, style, poster })
  const [prev, setPrev] = useState(null)
  const first = useRef(true)

  // Known while rendering, so the new layer mounts with the fade class and its
  // starting style applies.
  const changed = !first.current && last.current.key !== sourceKey && !reduced

  // Layout effect: the old layer is in place before the new one paints, so
  // there is no frame with the bare canvas between the two.
  useLayoutEffect(() => {
    if (!first.current && last.current.key !== sourceKey && !reduced) {
      setPrev({ style: last.current.style, poster: last.current.poster })
    }
    first.current = false
    last.current = { key: sourceKey, style, poster }
  }, [sourceKey, style, poster, reduced])

  // Its own effect: a change of the same source (a slider, a late poster)
  // during the fade must not cancel the removal of the old layer.
  useEffect(() => {
    if (!prev) return undefined
    const timer = setTimeout(() => setPrev(null), FADE_MS + 30)
    return () => clearTimeout(timer)
  }, [prev])

  return (
    <div className={`bgx-mini bgx-mini--${size}`} role="img" aria-label={t('wellKnown.bg.sheet.previewLabel')} data-testid={testId} data-none={!style.art && !style.theme ? 'true' : undefined} data-source={sourceKey}>
      {prev && <Layers style={prev.style} poster={prev.poster} />}
      <Layers key={sourceKey} style={style} poster={poster} fade={changed || prev !== null} />
      <div className="bgx-mini__ui" aria-hidden="true">
        <div className="bgx-mini__logo">LocalAI</div>
        <div className="bgx-mini__hello">{t('wellKnown.bg.sheet.hello')}</div>
        <div className="bgx-mini__cmd"><i /><i /><em /></div>
        <div className="bgx-mini__cards"><i /><i /><i /><i /></div>
      </div>
    </div>
  )
}
