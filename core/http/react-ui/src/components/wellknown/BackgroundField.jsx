/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import Icon from '../Icon'
import { filesApi } from '../../utils/api'
import { backgroundImagePath, backgroundVideoPath } from '../../utils/wellKnown'
import { currentFile, formatDuration, kindOfValue, selectedTileId } from '../../utils/backgroundPicker'
import { videoDuration } from '../../utils/backgroundThumbs'
import BackgroundPreview from './BackgroundPreview'
import BackgroundSheet from './BackgroundSheet'
import { sortEntries } from '../../utils/fileBrowser'

const IMAGE_FILE = /\.(png|jpe?g|webp|gif|avif)$/i
const VIDEO_FILE = /\.(mp4|webm|mov)$/i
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

const durations = new Map()

// The length of the video a background names, read once from its metadata.
function useVideoDuration(path) {
  const [d, setD] = useState(() => (path ? durations.get(path) : 0) || 0)
  useEffect(() => {
    if (!path) { setD(0); return undefined }
    if (durations.has(path)) { setD(durations.get(path)); return undefined }
    let live = true
    videoDuration(filesApi.contentUrl(`/${path}`, true)).then((v) => { durations.set(path, v); if (live) setD(v) })
    return () => { live = false }
  }, [path])
  return d
}

// BackgroundField is the card of a background in the settings: a small live
// preview, what it is, and Change and Remove. Change opens the picker sheet;
// the type of a file (picture or video) is read from the file, never asked.
// The value keeps the stored format: a home-relative path in image or video
// with fit, opacity, blur, overlay and grain, and any key it does not know.
export default function BackgroundField({ id, name, bgKey, value, onChange, disabled, describedBy }) {
  const { t } = useTranslation('workspace')
  const v = useMemo(() => (value && typeof value === 'object' && !Array.isArray(value) ? value : {}), [value])
  const [open, setOpen] = useState(false)
  // The test ids of Home keep their first names; another background has its own.
  const pre = bgKey === 'homeBackground' ? 'wk-bg' : `wk-${bgKey}`
  const tid = (s) => `${pre}-${s}`
  const kind = kindOfValue(v)
  const file = currentFile(v)
  const bad = (kind === 'video' && !backgroundVideoPath(v.video)) || (kind === 'image' && !backgroundImagePath(v.image))
  const length = useVideoDuration(kind === 'video' && !bad ? v.video : '')
  const fileName = file ? file.path.slice(file.path.lastIndexOf('/') + 1) : ''
  const title = file ? fileName : kind === 'color' ? v.color : t(`wellKnown.bg.sheet.special.${kind}.name`)
  const detail = file
    ? [t(`wellKnown.bg.sheet.kind.${file.kind}`), file.kind === 'video' && length ? formatDuration(length) : '', file.path].filter(Boolean).join(' \u00b7 ')
    : t(`wellKnown.bg.sheet.special.${kind}.sub`)
  const canClear = kind !== 'theme' || v.grain != null

  return (
    <div className="wk-bg" id={id} aria-describedby={describedBy} data-testid={`wk-field-${name}-${bgKey}`}>
      <div className="bgx-card">
        <BackgroundPreview value={v} bgKey={bgKey} sourceKey={selectedTileId(v)} size="small" testId={tid('preview')} />
        <div className="bgx-card__text">
          <b data-testid={tid('name')}>{title}</b>
          <span data-testid={tid('kind')}>{detail}</span>
          {bad && <p className="dk-field-error" role="alert" data-testid={tid(kind === 'video' ? 'video-error' : 'image-error')}>{t(kind === 'video' ? 'wellKnown.bg.videoBad' : 'wellKnown.bg.imageBad')}</p>}
          <div className="bgx-card__acts">
            <Button size="sm" icon="images" disabled={disabled} data-testid={tid('change')} onClick={() => setOpen(true)}>{t('wellKnown.bg.sheet.change')}</Button>
            {canClear && <Button size="sm" variant="ghost" icon="close" disabled={disabled} data-testid={tid('clear')} onClick={() => onChange({})}>{t('wellKnown.bg.sheet.remove')}</Button>}
          </div>
        </div>
      </div>
      {open && <BackgroundSheet bgKey={bgKey} value={v} testPrefix={pre} onClose={() => setOpen(false)} onApply={(next) => { onChange(next); setOpen(false) }} />}
    </div>
  )
}
