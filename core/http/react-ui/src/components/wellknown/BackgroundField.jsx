/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Segmented } from '../ui'
import Icon from '../Icon'
import { filesApi } from '../../utils/api'
import { backgroundImagePath, backgroundVideoPath, pageBackgroundStyle, backgroundVeil } from '../../utils/wellKnown'
import { sortEntries } from '../../utils/fileBrowser'
import { BACKGROUND_FALLBACK } from '../../theme/background-defaults'

const KINDS = ['theme', 'none', 'color', 'gradient', 'image', 'video']
const IMAGE_FILE = /\.(png|jpe?g|webp|gif|avif)$/i
const VIDEO_FILE = /\.(mp4|webm|mov)$/i
const LAYERS = ['plain', 'color', 'gradient', 'image', 'video']
const FALLBACK = BACKGROUND_FALLBACK

function kindOf(v) {
  if (v?.video) return 'video'
  if (v?.image) return 'image'
  if (v?.gradient) return 'gradient'
  if (v?.color) return 'color'
  return v?.plain ? 'none' : 'theme'
}

// ImagePicker walks the folders of the user's files and offers the pictures in
// the open one, or its videos with media="video". Its choice is a path without a leading slash, as the file stores it.
export function ImagePicker({ onPick, onClose, pre, media = 'image' }) {
  const fileType = media === 'video' ? VIDEO_FILE : IMAGE_FILE
  const { t } = useTranslation('workspace')
  const [at, setAt] = useState('/')
  const [state, setState] = useState({ status: 'loading', entries: [] })
  useEffect(() => {
    let live = true
    setState(s => ({ ...s, status: 'loading' }))
    filesApi.list(at)
      .then(res => { if (live) setState({ status: 'ready', entries: sortEntries((res.entries || []).filter(e => e.kind === 'dir' || (e.kind === 'file' && fileType.test(e.name)))) }) })
      .catch(() => { if (live) setState({ status: 'error', entries: [] }) })
    return () => { live = false }
  }, [at, fileType])
  const parts = at.split('/').filter(Boolean)
  return (
    <div className="wk-bgpick" data-testid={`${pre}-picker`}>
      <nav className="wk-bgpick__path" aria-label={t('breadcrumb')}>
        <button type="button" className="wk-linkbtn" onClick={() => setAt('/')}><Icon name="home" /> {t('home')}</button>
        {parts.map((p, i) => (
          <button key={p + i} type="button" className="wk-linkbtn" onClick={() => setAt(`/${parts.slice(0, i + 1).join('/')}`)}>/ {p}</button>
        ))}
      </nav>
      <ul className="wk-bgpick__list" aria-busy={state.status === 'loading'}>
        {state.status === 'error' && <li className="wk-bgpick__note" role="alert">{t('wellKnown.bg.pickFailed')}</li>}
        {state.status === 'ready' && state.entries.length === 0 && <li className="wk-bgpick__note">{t(media === 'video' ? 'wellKnown.bg.pickEmptyVideo' : 'wellKnown.bg.pickEmpty')}</li>}
        {state.entries.map(e => (
          <li key={e.path}>
            {e.kind === 'dir' ? (
              <button type="button" className="wk-bgpick__item" onClick={() => setAt(e.path)}><Icon name="folder" /><span>{e.name}</span></button>
            ) : (
              <button type="button" className="wk-bgpick__item" data-testid={`${pre}-pick-${e.name}`} onClick={() => onPick(e.path.replace(/^\/+/, ''))}>
                {media === 'video' ? <Icon name="video" /> : <img src={filesApi.contentUrl(e.path, true)} alt="" loading="lazy" />}<span>{e.name}</span>
              </button>
            )}
          </li>
        ))}
      </ul>
      <button type="button" className="wk-linkbtn" onClick={onClose}>{t('wellKnown.bg.pickClose')}</button>
    </div>
  )
}

// Preserve unknown fields when switching between custom backgrounds.
export default function BackgroundField({ id, name, bgKey, value, onChange, disabled, describedBy }) {
  const { t } = useTranslation('workspace')
  const v = useMemo(() => (value && typeof value === 'object' && !Array.isArray(value) ? value : {}), [value])
  const [picked, setPicked] = useState(null)
  const [browsing, setBrowsing] = useState(false)
  const kind = picked && kindOf(v) === 'theme' ? picked : kindOf(v)
  // The test ids of Home keep their first names; another background has its own.
  const pre = bgKey === 'homeBackground' ? 'wk-bg' : `wk-${bgKey}`
  const tid = (s) => `${pre}-${s}`

  const rest = (keep) => Object.fromEntries(Object.entries(v).filter(([k]) => !LAYERS.includes(k) || keep.includes(k)))
  const pickKind = (k) => {
    setPicked(k)
    setBrowsing((k === 'image' && !v.image) || (k === 'video' && !v.video))
    if (k === 'theme') onChange({})
    else if (k === 'none') onChange({ plain: true })
    else if (k === 'color') onChange({ ...rest([]), color: v.color || FALLBACK.color })
    else if (k === 'gradient') onChange({ ...rest([]), gradient: v.gradient || { from: FALLBACK.from, to: FALLBACK.to, angle: 135 } })
    else if (k === 'video') onChange({ ...rest(['image', 'video']) })
    else onChange({ ...rest([]), ...(v.image ? { image: v.image } : {}) })
  }
  const set = (k, val) => onChange({ ...v, [k]: val })
  const setGrad = (k, val) => set('gradient', { ...(v.gradient || { from: FALLBACK.from, to: FALLBACK.to }), [k]: val })
  const clear = () => { setPicked(null); setBrowsing(false); onChange({}) }

  const style = useMemo(() => pageBackgroundStyle(v, bgKey, (p) => filesApi.contentUrl(`/${p}`, true)), [v, bgKey])
  const imageBad = !!v.image && !backgroundImagePath(v.image)
  const videoBad = !!v.video && !backgroundVideoPath(v.video)
  const veilDefault = backgroundVeil(bgKey, kind)
  const fitSelect = (
    <label className="wk-bg__small">{t('wellKnown.bg.fit')}
      <span className="dk-select-wrap">
        <select className="dk-select" value={v.fit || 'cover'} disabled={disabled} data-testid={tid('fit')} onChange={e => set('fit', e.target.value)}>
          <option value="cover">{t('wellKnown.bg.fits.cover')}</option>
          <option value="contain">{t('wellKnown.bg.fits.contain')}</option>
        </select>
      </span>
    </label>
  )
  const colorOk = (c) => (/^#[0-9a-fA-F]{6}$/.test(c || '') ? c : FALLBACK.color)

  return (
    <div className="wk-bg" id={id} aria-describedby={describedBy} data-testid={`wk-field-${name}-${bgKey}`}>
      <Segmented mode="radio" label={t('wellKnown.bg.kind')} value={kind} onChange={pickKind}
        itemTestId={tid('kind-')} options={KINDS.map(id => ({ id, label: t(`wellKnown.bg.kinds.${id}`), disabled }))} />

      {kind === 'color' && (
        <span className="wk-color">
          <input type="color" className="wk-color__swatch" aria-label={t('wellKnown.bg.color')} value={colorOk(v.color)} disabled={disabled} onChange={e => set('color', e.target.value)} />
          <input type="text" className="dk-input dk-mono" aria-label={t('wellKnown.bg.color')} data-testid={tid('color')} value={v.color || ''} maxLength={7} disabled={disabled} onChange={e => set('color', e.target.value)} />
        </span>
      )}

      {kind === 'gradient' && (
        <div className="wk-bg__row">
          <label className="wk-bg__small">{t('wellKnown.bg.from')}
            <input type="color" className="wk-color__swatch" value={colorOk(v.gradient?.from)} disabled={disabled} data-testid={tid('from')} onChange={e => setGrad('from', e.target.value)} />
          </label>
          <label className="wk-bg__small">{t('wellKnown.bg.to')}
            <input type="color" className="wk-color__swatch" value={colorOk(v.gradient?.to)} disabled={disabled} data-testid={tid('to')} onChange={e => setGrad('to', e.target.value)} />
          </label>
          <label className="wk-bg__small">{t('wellKnown.bg.shape')}
            <span className="dk-select-wrap">
              <select className="dk-select" value={v.gradient?.type || 'linear'} disabled={disabled} data-testid={tid('shape')} onChange={e => setGrad('type', e.target.value)}>
                <option value="linear">{t('wellKnown.bg.linear')}</option>
                <option value="radial">{t('wellKnown.bg.radial')}</option>
              </select>
            </span>
          </label>
          {v.gradient?.type !== 'radial' && <label className="wk-bg__small wk-bg__grow">{t('wellKnown.bg.angle', { n: v.gradient?.angle ?? 180 })}
            <input type="range" min="0" max="360" step="5" value={v.gradient?.angle ?? 180} disabled={disabled} data-testid={tid('angle')} onChange={e => setGrad('angle', Number(e.target.value))} />
          </label>}
        </div>
      )}

      {kind === 'image' && (
        <div className="wk-bg__stack">
          <div className="wk-bg__row">
            <input type="text" className="dk-input" aria-label={t('wellKnown.bg.imagePath')} data-testid={tid('image')} placeholder="Pictures/sky.jpg" value={v.image || ''} maxLength={400} disabled={disabled} aria-invalid={imageBad ? 'true' : undefined} onChange={e => set('image', e.target.value)} />
            <button type="button" className="dk-btn dk-btn--sm dk-btn--secondary" disabled={disabled} data-testid={tid('browse')} onClick={() => setBrowsing(b => !b)}>
              <Icon name="folder" /> {t('wellKnown.bg.choose')}
            </button>
          </div>
          {imageBad && <p className="dk-field-error" data-testid={tid('image-error')}>{t('wellKnown.bg.imageBad')}</p>}
          {browsing && <ImagePicker pre={pre} onPick={(p) => { set('image', p); setBrowsing(false) }} onClose={() => setBrowsing(false)} />}
          {fitSelect}
        </div>
      )}

      {kind === 'video' && (
        <div className="wk-bg__stack">
          <div className="wk-bg__row">
            <input type="text" className="dk-input" aria-label={t('wellKnown.bg.videoPath')} data-testid={tid('video')} placeholder="Videos/loop.mp4" value={v.video || ''} maxLength={400} disabled={disabled} aria-invalid={videoBad ? 'true' : undefined} onChange={e => set('video', e.target.value)} />
            <button type="button" className="dk-btn dk-btn--sm dk-btn--secondary" disabled={disabled} data-testid={tid('browse-video')} onClick={() => setBrowsing(b => !b)}>
              <Icon name="folder" /> {t('wellKnown.bg.chooseVideo')}
            </button>
          </div>
          {videoBad && <p className="dk-field-error" data-testid={tid('video-error')}>{t('wellKnown.bg.videoBad')}</p>}
          {browsing && <ImagePicker pre={pre} media="video" onPick={(p) => { set('video', p); setBrowsing(false) }} onClose={() => setBrowsing(false)} />}
          <input type="text" className="dk-input" aria-label={t('wellKnown.bg.posterPath')} data-testid={tid('poster')} placeholder={t('wellKnown.bg.posterHint')} value={v.image || ''} maxLength={400} disabled={disabled} aria-invalid={imageBad ? 'true' : undefined} onChange={e => set('image', e.target.value)} />
          {imageBad && <p className="dk-field-error" data-testid={tid('poster-error')}>{t('wellKnown.bg.imageBad')}</p>}
          {fitSelect}
        </div>
      )}

      {kind !== 'none' && kind !== 'theme' && (
        <div className="wk-bg__tune">
          <label className="wk-bg__small">{t('wellKnown.bg.opacity', { n: Math.round((v.opacity ?? 1) * 100) })}
            <input type="range" min="0" max="1" step="0.05" value={v.opacity ?? 1} disabled={disabled} data-testid={tid('opacity')} onChange={e => set('opacity', Number(e.target.value))} />
          </label>
          <label className="wk-bg__small">{t('wellKnown.bg.blur', { n: v.blur ?? 0 })}
            <input type="range" min="0" max="40" step="1" value={v.blur ?? 0} disabled={disabled} data-testid={tid('blur')} onChange={e => set('blur', Number(e.target.value))} />
          </label>
          <label className="wk-bg__small">{t('wellKnown.bg.overlay', { n: Math.round((v.overlay ?? veilDefault) * 100) })}
            <input type="range" min="0" max="1" step="0.05" value={v.overlay ?? veilDefault} disabled={disabled} data-testid={tid('overlay')} onChange={e => set('overlay', Number(e.target.value))} />
          </label>
        </div>
      )}

      {kind !== 'none' && (
        <label className="wk-bg__small">{t('wellKnown.bg.grain', { n: Math.round(style.grain * 100) })}
          <input type="range" min="0" max="1" step="0.01" value={style.grain} disabled={disabled} data-testid={tid('grain')} onChange={e => set('grain', Number(e.target.value))} />
        </label>
      )}

      {(style.art || style.theme || style.texture) && (
        <div className={`wk-bg__preview${style.theme ? ' bg-layer--theme' : ''}`} aria-hidden="true" data-testid={tid('preview')}>
          {style.art && <div className="bg-layer__art" style={style.art}>
            {style.video && <video className={`bg-layer__video${style.video.fit === 'contain' ? ' bg-layer__video--contain' : ''}`} src={style.video.src} poster={style.video.poster} muted playsInline preload="metadata" data-testid={tid('preview-video')} />}
          </div>}
          {style.scrim && <div className="bg-layer__scrim" style={style.scrim} />}
          {style.texture && <div className="bg-layer__grain" style={style.texture} />}
        </div>
      )}

      {(kind !== 'theme' || v.grain != null) && (
        <div className="wk-actions">
          <button type="button" className="wk-linkbtn" disabled={disabled} data-testid={tid('clear')} onClick={clear}>
            <Icon name="close" /> {t('wellKnown.bg.clear')}
          </button>
        </div>
      )}
    </div>
  )
}
