/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Dialog from '../Dialog'
import Button from '../ui/Button'
import Icon from '../Icon'
import PreviewBody, { TEXT_LIMIT, UnknownCard } from '../files/PreviewBody'
import PdfFile from './PdfFile'
import ZoomImage from './ZoomImage'
import useImageSrc from './useImageSrc'
import useObjectUrl from '../../hooks/useObjectUrl'
import { useSlotContributions } from '../../addons/useAddonRegistry'
import { filesApi } from '../../utils/api'
import { extensionOf, fileSize } from '../../utils/fileInfo'
import { blockView, languageOf, viewOf } from '../../utils/previewPane'
import { ZOOM_STEP, clampZoom, stepIndex } from '../../utils/viewerModel'
import './viewer.css'

// The large view of one file, over the whole window, with previous and next
// through the files around it. An item (utils/viewerModel) is a file of the
// person's (path), a file not sent yet (blob), an image address (src), or
// what a caller already read (data for a PDF, code for text). onDownload, when
// given, replaces the download link.
export default function FileViewer({ items, index, onIndex, onClose, onDownload }) {
  const { t } = useTranslation(['common', 'chat'])
  const item = items[index] || items[0]
  const count = items.length
  const frame = useRef(null)
  const image = useRef(null)
  const [scale, setScale] = useState(1)
  const [full, setFull] = useState(false)
  const canFullScreen = typeof document !== 'undefined' && !!document.fullscreenEnabled
  // An add-on that previews the extension draws the file of the person's.
  const ext = extensionOf(item.name)
  const addon = useSlotContributions('files.preview', !!item.path && !!ext, ext || undefined)
  const custom = !!item.path && addon.length > 0
  const zooms = !custom && (item.kind === 'image' || item.kind === 'pdf')
  const go = (delta) => { if (count > 1) onIndex?.(stepIndex(index, delta, count)) }
  const zoomBy = (factor) => {
    if (item.kind === 'image') image.current?.zoomBy(factor)
    else setScale(s => clampZoom(s * factor))
  }
  const fit = () => {
    if (item.kind === 'image') image.current?.fit()
    else setScale(1)
  }

  useEffect(() => { setScale(1) }, [item.key])

  useEffect(() => {
    const onChange = () => setFull(!!document.fullscreenElement)
    document.addEventListener('fullscreenchange', onChange)
    return () => {
      document.removeEventListener('fullscreenchange', onChange)
      if (document.fullscreenElement) document.exitFullscreen?.()
    }
  }, [])

  // The keys of the latest render, behind one listener.
  const keys = useRef(null)
  keys.current = (e) => {
    // A click on the picture leaves the focus on the dialog, and a step can take
    // the focused element away: both still belong to the viewer.
    const root = frame.current?.closest('.fv')
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || !root || (e.target !== document.body && !root.contains(e.target))) return
    // A player, a field, an editor or a set of tabs keeps its own keys.
    const own = e.target.closest?.('video, audio, input, textarea, select, iframe, [contenteditable="true"], [role="slider"], [role="tablist"], [role="grid"]')
    if (own) return
    const panned = image.current && item.kind === 'image' && image.current.scale() > 1
    if ((e.key === 'ArrowRight' || e.key === 'ArrowLeft') && !panned) {
      if (e.target.closest?.('pre, table, .ao-viewer__pdf')) return
      e.preventDefault()
      go(e.key === 'ArrowRight' ? 1 : -1)
    } else if (zooms && (e.key === '+' || e.key === '=')) { e.preventDefault(); zoomBy(ZOOM_STEP) }
    else if (zooms && e.key === '-') { e.preventDefault(); zoomBy(1 / ZOOM_STEP) }
    else if (zooms && e.key === '0') { e.preventDefault(); fit() }
  }
  useEffect(() => {
    const on = (e) => keys.current(e)
    document.addEventListener('keydown', on)
    return () => document.removeEventListener('keydown', on)
  }, [])

  const toggleFull = () => {
    if (document.fullscreenElement) document.exitFullscreen?.()
    else frame.current?.closest('.fv')?.requestFullscreen?.().catch(() => {})
  }

  const meta = [item.size > 0 ? fileSize(item.size) : '', count > 1 ? t('viewer.position', { n: index + 1, total: count }) : ''].filter(Boolean).join(' · ')

  return (
    <Dialog title={null} closable={false} ariaLabel={t('viewer.label', { name: item.name })} className="fv" onClose={onClose} testId="file-viewer">
      <div className="fv__frame" ref={frame}>
        <div className="fv__bar">
          <div className="fv__title">
            <h3 className="fv__name" title={item.name}>{item.name}</h3>
            <p className="fv__meta" aria-live="polite">{meta}</p>
          </div>
          <div className="fv__acts" role="toolbar" aria-label={t('viewer.actions')}>
            {zooms && (
              <>
                <Button size="sm" variant="ghost" icon="minus" onClick={() => zoomBy(1 / ZOOM_STEP)} aria-label={t('viewer.zoomOut')} title={t('viewer.zoomOut')} />
                <Button size="sm" variant="ghost" onClick={fit} aria-label={t('viewer.fit')} title={t('viewer.fit')} data-testid="viewer-zoom">{`${Math.round(scale * 100)}%`}</Button>
                <Button size="sm" variant="ghost" icon="plus" onClick={() => zoomBy(ZOOM_STEP)} aria-label={t('viewer.zoomIn')} title={t('viewer.zoomIn')} />
              </>
            )}
            {item.path && (
              <Button size="sm" variant="ghost" icon="folder" to={`/app/files?path=${encodeURIComponent(item.path.slice(0, item.path.lastIndexOf('/')) || '/')}`}
                onClick={onClose} data-testid="viewer-open-files" aria-label={t('chat:preview.openInFiles')} title={t('chat:preview.openInFiles')} />
            )}
            <Download key={item.key} item={item} onDownload={onDownload} label={t('viewer.download', { name: item.name })} />
            {canFullScreen && (
              <Button size="sm" variant="ghost" icon={full ? 'minimize' : 'maximize'} onClick={toggleFull}
                aria-label={t(full ? 'viewer.exitFullScreen' : 'viewer.fullScreen')} title={t(full ? 'viewer.exitFullScreen' : 'viewer.fullScreen')} />
            )}
            <Button size="sm" variant="ghost" icon="close" onClick={onClose} data-autofocus aria-label={t('viewer.close')} title={t('viewer.close')} />
          </div>
        </div>
        <div className="fv__stage" data-kind={item.kind} data-testid="viewer-stage">
          <Stage key={item.key} item={item} custom={custom} scale={scale} imageRef={image} onZoom={setScale} onSwipe={go} />
        </div>
        {count > 1 && (
          <>
            <button type="button" className="fv__nav fv__nav--prev" onClick={() => go(-1)} aria-label={t('viewer.previous')}><Icon name="chevron-left" /></button>
            <button type="button" className="fv__nav fv__nav--next" onClick={() => go(1)} aria-label={t('viewer.next')}><Icon name="chevron-right" /></button>
          </>
        )}
      </div>
    </Dialog>
  )
}

function Download({ item, onDownload, label }) {
  // Plain bytes, so the address of the browser's copy never renders.
  const [plain, setPlain] = useState(null)
  useEffect(() => { setPlain(item.blob ? new Blob([item.blob], { type: 'application/octet-stream' }) : null) }, [item.blob])
  const local = useObjectUrl(plain)
  const href = item.path ? filesApi.contentUrl(item.path) : local || item.src
  if (onDownload) return <Button size="sm" variant="ghost" icon="download" onClick={onDownload} aria-label={label} title={label} />
  if (!href) return null
  // An address of another site ignores `download`: it must not replace the app.
  const target = /^(https?:)?\/\//i.test(href) ? '_blank' : undefined
  return <Button size="sm" variant="ghost" icon="download" href={href} target={target} download={item.name} rel="noopener noreferrer" aria-label={label} title={label} />
}

function Stage({ item, custom, scale, imageRef, onZoom, onSwipe }) {
  const { t } = useTranslation('workspace')
  const asFile = { type: 'file', path: item.path, name: item.name, size: item.size, mime: item.mime }
  if (custom) return <div className="fv__doc"><PreviewBody item={asFile} /></div>
  switch (item.kind) {
    case 'image': return <ImageStage item={item} imageRef={imageRef} onZoom={onZoom} onSwipe={onSwipe} />
    case 'pdf': return <div className="fv__pdf"><PdfFile path={item.path} blob={item.blob} data={item.data} name={item.name} zoom={scale} /></div>
    case 'audio':
    case 'video': return <MediaStage item={item} />
    default:
      if (item.path) return <div className="fv__doc"><PreviewBody item={asFile} /></div>
      if (item.code !== undefined) return <div className="fv__doc"><pre className="pv__text">{item.code}</pre></div>
      return <LocalDoc item={item} t={t} />
  }
}

function ImageStage({ item, imageRef, onZoom, onSwipe }) {
  const { t } = useTranslation('common')
  const src = useImageSrc(item)
  const [broken, setBroken] = useState(false)
  useEffect(() => { setBroken(false) }, [src])
  if (broken) return <p className="fv-note" role="alert" data-testid="viewer-problem">{t('viewer.failed', { name: item.name })}</p>
  if (!src) return <p className="fv-note" role="status">{t('viewer.loading', { name: item.name })}</p>
  return <ZoomImage ref={imageRef} src={src} alt={item.name} onZoom={onZoom} onSwipe={onSwipe} onError={() => setBroken(true)} />
}

function MediaStage({ item }) {
  const { t } = useTranslation('common')
  const local = useObjectUrl(item.blob || null)
  const [broken, setBroken] = useState(false)
  const src = item.path ? filesApi.contentUrl(item.path, true) : local || item.src
  if (broken) return <p className="fv-note" role="alert" data-testid="viewer-problem">{t('viewer.failed', { name: item.name })}</p>
  if (!src) return null
  const Player = item.kind
  return <Player className={`fv__${item.kind}`} src={src} controls playsInline preload="metadata" aria-label={item.name} data-testid={`viewer-${item.kind}`} onError={() => setBroken(true)} />
}

// A file not sent yet: its text when it is text, else what it is.
function LocalDoc({ item, t }) {
  const view = viewOf(item.name, item.mime)
  // A table is read by the server; before the send its text is what there is.
  const textual = ['markdown', 'json', 'code', 'text', 'html'].includes(view) || /\.(csv|tsv)$/i.test(item.name)
  const [code, setCode] = useState(null)
  useEffect(() => {
    let current = true
    if (textual && item.blob) item.blob.slice(0, TEXT_LIMIT).text().then((s) => { if (current) setCode(s) })
    return () => { current = false }
  }, [item.blob, textual])
  if (!textual || !item.blob) return <div className="fv__doc"><UnknownCard item={{ type: 'local', name: item.name, size: item.size, mime: item.mime }} t={t} /></div>
  if (code === null) return null
  const lang = languageOf(item.name)
  const block = { type: 'block', name: item.name, code, lang, view: /\.(csv|tsv)$/i.test(item.name) ? 'text' : blockView(lang, code) }
  return <div className="fv__doc"><PreviewBody item={block} /></div>
}
