/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import Icon from '../Icon'
import { Button, Segmented } from '../ui'
import SearchField from '../ui/SearchField'
import { filesApi } from '../../utils/api'
import { THUMB_LIMIT } from '../../utils/fileBrowser'
import { BACKGROUND_FALLBACK } from '../../theme/background-defaults'
import { backgroundVeil } from '../../utils/wellKnown'
import {
  FOLDERS, PAGE_SIZE, choose, countFilters, filterItems, folderOf, formatDuration, gridKey, itemFromEntry, itemsFromListings,
  kindOfValue, leadTiles, mediaKind, needsMore, nextShown, openDraft, pageOf, readMine, rememberMine, searchKey,
  selectedTileId, setDraft, withCurrent, applyDraft, isChanged, FILTERS, SORTS,
} from '../../utils/backgroundPicker'
import { posterCached, videoPoster } from '../../utils/backgroundThumbs'
import BackgroundPreview from './BackgroundPreview'

const FALLBACK = BACKGROUND_FALLBACK
const ACCEPT = 'image/png,image/jpeg,image/webp,image/gif,image/avif,video/mp4,video/webm,video/quicktime,.png,.jpg,.jpeg,.webp,.gif,.avif,.mp4,.webm,.mov'
const SKELETONS = 12
const posterKey = (item) => `${item.path}:${item.modified}:${item.size}`
const fileUrl = (item) => filesApi.contentUrl(`/${item.path}`, true)

// One shared IntersectionObserver for every tile of the grid. A tile asks to
// be told when it enters or leaves the view; without the API every tile counts
// as in view.
function useTileObserver(rootRef) {
  const [io, setIo] = useState(null)
  useEffect(() => {
    const root = rootRef.current
    if (!root || typeof IntersectionObserver === 'undefined') { setIo({ observe: (el, cb) => { cb(true); return () => {} } }); return undefined }
    const callbacks = new Map()
    const observer = new IntersectionObserver((entries) => {
      for (const e of entries) callbacks.get(e.target)?.(e.isIntersecting)
    }, { root, rootMargin: '80px 0px' })
    setIo({
      observe(el, cb) {
        callbacks.set(el, cb)
        observer.observe(el)
        return () => { callbacks.delete(el); observer.unobserve(el) }
      },
    })
    return () => observer.disconnect()
  }, [rootRef])
  return io
}

// The picture of a file tile: an image loads its own file once the tile has
// been in view; a video draws one frame in the browser. Both are lazy, and a
// video whose tile leaves the view before the frame is ready is dropped.
function Thumb({ item, io, onDuration }) {
  const { t } = useTranslation('workspace')
  const ref = useRef(null)
  const [visible, setVisible] = useState(false)
  const [seen, setSeen] = useState(false)
  const [failed, setFailed] = useState(false)
  const key = posterKey(item)
  const [poster, setPoster] = useState(() => (item.kind === 'video' ? posterCached(key) : undefined))
  useEffect(() => {
    if (!io || !ref.current) return undefined
    return io.observe(ref.current, (on) => { setVisible(on); if (on) setSeen(true) })
  }, [io])
  useEffect(() => {
    if (item.kind !== 'video' || poster || failed || !visible) return undefined
    const ctl = new AbortController()
    videoPoster(key, fileUrl(item), ctl.signal)
      .then((p) => { setPoster(p); onDuration?.(item.id, p.duration) })
      .catch((e) => { if (!ctl.signal.aborted) setFailed(true) })
    return () => ctl.abort()
  }, [item, key, visible, poster, failed, onDuration])
  useEffect(() => { if (poster?.duration) onDuration?.(item.id, poster.duration) }, [poster, item.id, onDuration])
  const big = item.kind === 'image' && item.size > THUMB_LIMIT
  const src = item.kind === 'image' ? (seen && !big && !failed ? fileUrl(item) : '') : poster?.url
  return (
    <span className="bgx-thumb" ref={ref} data-loaded={src ? 'true' : undefined}>
      {src ? <img src={src} alt="" decoding="async" draggable="false" onError={() => setFailed(true)} /> : (seen && (failed || big) ? <Icon name={item.kind === 'video' ? 'video' : 'image'} /> : null)}
      {item.kind === 'video' && (
        <span className="bgx-play" title={t('wellKnown.bg.sheet.videoBadge')}>
          <Icon name="play" />{poster?.duration ? formatDuration(poster.duration) : ''}
        </span>
      )}
    </span>
  )
}

// A node whose look comes from custom properties set here, so the colours and
// the progress of a tile need no inline style attribute.
function useCssVars(ref, vars) {
  const text = JSON.stringify(vars)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    for (const [k, v] of Object.entries(JSON.parse(text))) el.style.setProperty(k, v)
  }, [ref, text])
}

function SpecialThumb({ id, draft }) {
  const ref = useRef(null)
  const g = draft.gradient || { from: FALLBACK.from, to: FALLBACK.to }
  useCssVars(ref, { '--bgx-c': draft.color || FALLBACK.color, '--bgx-from': g.from, '--bgx-to': g.to })
  if (id === 'color') return <span ref={ref} className="bgx-thumb bgx-thumb--color" />
  if (id === 'gradient') return <span ref={ref} className="bgx-thumb bgx-thumb--gradient" />
  return <span className="bgx-thumb bgx-thumb--special"><Icon name={id === 'theme' ? 'palette' : 'ban'} /></span>
}

function Progress({ busy, label }) {
  const ref = useRef(null)
  useCssVars(ref, { '--bgx-pct': `${busy.pct}%` })
  return (
    <div className="bgx-progress" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow={busy.pct} aria-label={label}>
      <span>{label}</span>
      <i ref={ref} />
    </div>
  )
}

const colorOk = (c) => (/^#[0-9a-fA-F]{6}$/.test(c || '') ? c : FALLBACK.color)

// BackgroundSheet is the wide sheet of the background picker. The person tries
// a choice in the draft and sees it behind a small Home; the field only
// changes on Apply, and Cancel (or Escape) leaves it as it was.
export default function BackgroundSheet({ bgKey, value, testPrefix, onApply, onClose }) {
  const { t } = useTranslation('workspace')
  const [state, setState] = useState(() => openDraft(value))
  const draft = state.draft
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState('all')
  const [sort, setSort] = useState('recent')
  const [shown, setShown] = useState(PAGE_SIZE)
  const [list, setList] = useState({ status: 'loading', items: [] })
  const [active, setActive] = useState(0)
  const [durations, setDurations] = useState({})
  const [busy, setBusy] = useState(null)
  const [note, setNote] = useState('')
  const [dragging, setDragging] = useState(false)
  const scrollRef = useRef(null)
  const gridRef = useRef(null)
  const barRef = useRef(null)
  const focusSearch = () => barRef.current?.querySelector('input[type="search"]')?.focus()
  const fileRef = useRef(null)
  const sentinelRef = useRef(null)
  const io = useTileObserver(scrollRef)
  const pre = testPrefix

  const load = useCallback(() => {
    let live = true
    setList({ status: 'loading', items: [] })
    const mine = readMine(typeof localStorage !== 'undefined' ? localStorage : null)
    // A folder that does not exist yet is an empty one; any other failure of
    // every folder is an error.
    Promise.allSettled(FOLDERS.map(f => filesApi.list(f))).then((results) => {
      if (!live) return
      const ok = results.filter(r => r.status === 'fulfilled').map(r => r.value)
      const hard = results.filter(r => r.status === 'rejected' && r.reason?.status !== 404)
      if (ok.length === 0 && hard.length > 0) setList({ status: 'error', items: [] })
      else setList({ status: 'ready', items: itemsFromListings(ok, mine) })
    })
    return () => { live = false }
  }, [])
  useEffect(() => load(), [load])

  const all = useMemo(() => withCurrent(list.items, value), [list.items, value])
  const counts = useMemo(() => countFilters(all), [all])
  const filtered = useMemo(() => filterItems(all, { query, filter, sort }), [all, query, filter, sort])
  const page = pageOf(filtered, shown)
  const lead = useMemo(() => leadTiles({ filter, query }), [filter, query])
  const tiles = useMemo(() => [...lead, ...page.items.map(item => ({ type: 'file', id: item.id, item }))], [lead, page.items])

  // A new search, filter or sort starts again at the first page and tile.
  useEffect(() => { setShown(PAGE_SIZE); setActive(0); scrollRef.current?.scrollTo?.({ top: 0 }) }, [query, filter, sort])

  const loadMore = useCallback(() => setShown(s => nextShown(s, filtered.length)), [filtered.length])
  // The sentinel under the grid loads the next page as it nears the view.
  useEffect(() => {
    const el = sentinelRef.current
    if (!el || !page.more || typeof IntersectionObserver === 'undefined') return undefined
    const o = new IntersectionObserver((es) => { if (es.some(e => e.isIntersecting)) loadMore() }, { root: scrollRef.current, rootMargin: '240px 0px' })
    o.observe(el)
    return () => o.disconnect()
  }, [page.more, page.shown, loadMore])

  const onDuration = useCallback((id, d) => setDurations(prev => (prev[id] === d ? prev : { ...prev, [id]: d })), [])

  const selected = selectedTileId(draft)
  const kind = kindOfValue(draft)
  const tuneOn = kind !== 'theme' && kind !== 'none'
  const setValue = (v) => setState(s => setDraft(s, v))
  const set = (k, v) => setValue({ ...draft, [k]: v })
  const setGrad = (k, v) => set('gradient', { ...(draft.gradient || { from: FALLBACK.from, to: FALLBACK.to, angle: 135 }), [k]: v })

  const pick = (tile) => {
    if (tile.type === 'upload') { fileRef.current?.click(); return }
    if (tile.type === 'special') setValue(choose(draft, { type: tile.id }, FALLBACK))
    else setValue(choose(draft, { type: 'file', path: tile.item.path, kind: tile.item.kind }, FALLBACK))
  }

  const columns = () => {
    const cols = gridRef.current ? getComputedStyle(gridRef.current).gridTemplateColumns.split(' ').filter(Boolean).length : 1
    return Math.max(1, cols)
  }
  const moveTo = (i) => {
    setActive(i)
    const cols = columns()
    if (needsMore(i, cols, tiles.length, page.more)) loadMore()
    requestAnimationFrame(() => document.getElementById(`${pre}-tile-${i}`)?.scrollIntoView?.({ block: 'nearest' }))
  }
  const onGridKey = (e) => {
    // The sheet leaves Escape alone inside a listbox (it belongs to dropdowns); here it cancels.
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose(); return }
    const r = gridKey({ key: e.key, index: active, cols: columns(), count: tiles.length, typing: false, mods: e.altKey || e.ctrlKey || e.metaKey })
    if (!r) return
    e.preventDefault()
    e.stopPropagation()
    if (r.move !== undefined) moveTo(r.move)
    else if (r.choose && tiles[active]) pick(tiles[active])
    else if (r.search) focusSearch()
  }
  // "/" reaches the search box from anywhere in the sheet but a text field.
  const onSheetKey = (e) => {
    if (e.key !== '/' || e.altKey || e.ctrlKey || e.metaKey) return
    if (e.target.closest?.('input, textarea, select')) return
    e.preventDefault()
    focusSearch()
  }
  const onSearchKey = (e) => {
    if (searchKey(e.key)) { e.preventDefault(); gridRef.current?.focus() }
  }

  // ---- Upload ---------------------------------------------------------------
  const upload = async (files) => {
    const picked = Array.from(files || [])
    const usable = picked.map(file => ({ file, kind: mediaKind(file.name, file.type) })).filter(x => x.kind)
    setNote(picked.length > usable.length ? t('wellKnown.bg.sheet.ignored', { count: picked.length - usable.length }) : '')
    if (usable.length === 0) return
    const mine = readMine(typeof localStorage !== 'undefined' ? localStorage : null)
    const added = []
    let failed = 0
    for (let i = 0; i < usable.length; i++) {
      const { file, kind: k } = usable[i]
      setBusy({ done: i, total: usable.length, pct: 0 })
      try {
        const res = await filesApi.uploadWithProgress(`${folderOf(k)}/${file.name}`, file, {
          onProgress: (loaded) => setBusy({ done: i, total: usable.length, pct: file.size ? Math.round((loaded / file.size) * 100) : 0 }),
        })
        const path = (res?.path || `${folderOf(k)}/${res?.name || file.name}`)
        added.push(itemFromEntry({ kind: 'file', name: res?.name || file.name, path, size: file.size, modified: new Date().toISOString() }, mine))
      } catch { failed++ }
    }
    setBusy(null)
    if (failed) setNote(t('wellKnown.bg.sheet.uploadFailed', { count: failed }))
    const items = added.filter(Boolean)
    if (items.length === 0) return
    const marked = rememberMine(typeof localStorage !== 'undefined' ? localStorage : null, items.map(i => i.path))
    setList(l => ({ status: 'ready', items: [...items.map(i => ({ ...i, mine: marked.has(i.path) })), ...l.items.filter(x => !items.some(i => i.id === x.id))] }))
    setFilter('all')
    setSort('recent')
    setQuery('')
    setValue(choose(draft, { type: 'file', path: items[0].path, kind: items[0].kind }, FALLBACK))
  }
  const onDrop = (e) => {
    e.preventDefault()
    setDragging(false)
    if (e.dataTransfer?.files?.length) upload(e.dataTransfer.files)
  }
  const dragProps = {
    onDragEnter: (e) => { if (e.dataTransfer?.types?.includes('Files')) { e.preventDefault(); setDragging(true) } },
    onDragOver: (e) => { if (e.dataTransfer?.types?.includes('Files')) e.preventDefault() },
    onDragLeave: (e) => { if (!e.currentTarget.contains(e.relatedTarget)) setDragging(false) },
    onDrop,
  }

  // ---- What the footer and the preview say about the choice ------------------
  const file = useMemo(() => all.find(i => i.id === selected), [all, selected])
  const dur = file ? (durations[file.id] ?? posterCached(posterKey(file))?.duration) : 0
  const previewPoster = file?.kind === 'video' ? posterCached(posterKey(file))?.url : undefined
  const veil = draft.overlay ?? backgroundVeil(bgKey, kind)
  const name = file ? file.name : t(`wellKnown.bg.sheet.special.${kind}.name`)
  const what = file
    ? [t(`wellKnown.bg.sheet.kind.${file.kind}`), dur ? formatDuration(dur) : '', file.folder].filter(Boolean).join(' · ')
    : t(`wellKnown.bg.sheet.special.${kind}.sub`)
  const changed = isChanged(state)

  const range = (id, label, shown_, min, max, step, val, onChange, disabled) => (
    <label className="bgx-range">
      <span>{label}</span><output>{shown_}</output>
      <input type="range" min={min} max={max} step={step} value={val} disabled={disabled} data-testid={`${pre}-${id}`} aria-label={label} onChange={e => onChange(Number(e.target.value))} />
    </label>
  )

  const empty = list.status === 'ready' && all.length === 0
  const none = list.status === 'ready' && all.length > 0 && filtered.length === 0

  return (
    <SideSheet
      large
      title={t('wellKnown.bg.sheet.title')}
      onClose={onClose}
      closeLabel={t('wellKnown.bg.sheet.cancel')}
      testId={`${pre}-sheet`}
      labelId={`${pre}-sheet-title`}
      initialFocus="[data-bg-grid]"
      bodyClass="bgx-body"
      footClass="bgx-foot"
      footer={(
        <>
          <span className="bgx-picked" aria-live="polite"><b>{name}</b> {what}{changed ? ` · ${t('wellKnown.bg.sheet.notApplied')}` : ''}</span>
          <Button variant="ghost" onClick={onClose} data-testid={`${pre}-cancel`}>{t('wellKnown.bg.sheet.cancel')}</Button>
          <Button variant="primary" onClick={() => onApply(applyDraft(state))} data-testid={`${pre}-apply`}>{t('wellKnown.bg.sheet.apply')}</Button>
        </>
      )}
    >
      <div className="bgx" onKeyDown={onSheetKey}>
        <section className="bgx-left" aria-label={t('wellKnown.bg.sheet.previewLabel')}>
          <BackgroundPreview value={draft} bgKey={bgKey} sourceKey={selected} poster={previewPoster} size="big" testId={`${pre}-sheet-preview`} />
          <div className="bgx-ctl">
            {range('opacity', t('wellKnown.bg.sheet.intensity'), `${Math.round((draft.opacity ?? 1) * 100)}%`, 0, 1, 0.05, draft.opacity ?? 1, v => set('opacity', v), !tuneOn)}
            {range('blur', t('wellKnown.bg.sheet.blur'), `${draft.blur ?? 0} px`, 0, 40, 1, draft.blur ?? 0, v => set('blur', v), !tuneOn)}
            {range('overlay', t('wellKnown.bg.sheet.veil'), `${Math.round(veil * 100)}%`, 0, 1, 0.05, veil, v => set('overlay', v), !tuneOn)}
            {range('grain', t('wellKnown.bg.sheet.grain'), `${Math.round((draft.grain ?? (kind === 'theme' ? 0.12 : 0)) * 100)}%`, 0, 1, 0.01, draft.grain ?? (kind === 'theme' ? 0.12 : 0), v => set('grain', v), kind === 'none')}
            <div className="bgx-fit">
              <span id={`${pre}-fit-label`}>{t('wellKnown.bg.fit')}</span>
              <Segmented mode="radio" labelledBy={`${pre}-fit-label`} value={draft.fit === 'contain' ? 'contain' : 'cover'} onChange={v => set('fit', v)}
                itemTestId={`${pre}-fit-`}
                options={[{ id: 'cover', label: t('wellKnown.bg.sheet.fitCover'), disabled: !file }, { id: 'contain', label: t('wellKnown.bg.sheet.fitContain'), disabled: !file }]} />
            </div>
            {kind === 'color' && (
              <div className="bgx-colors">
                <span>{t('wellKnown.bg.color')}</span>
                <input type="color" className="wk-color__swatch" aria-label={t('wellKnown.bg.color')} value={colorOk(draft.color)} data-testid={`${pre}-color`} onChange={e => set('color', e.target.value)} />
              </div>
            )}
            {kind === 'gradient' && (
              <div className="bgx-colors">
                <label>{t('wellKnown.bg.from')} <input type="color" className="wk-color__swatch" value={colorOk(draft.gradient?.from)} data-testid={`${pre}-from`} onChange={e => setGrad('from', e.target.value)} /></label>
                <label>{t('wellKnown.bg.to')} <input type="color" className="wk-color__swatch" value={colorOk(draft.gradient?.to)} data-testid={`${pre}-to`} onChange={e => setGrad('to', e.target.value)} /></label>
                <label>{t('wellKnown.bg.shape')}
                  <span className="dk-select-wrap">
                    <select className="dk-select" value={draft.gradient?.type || 'linear'} data-testid={`${pre}-shape`} onChange={e => setGrad('type', e.target.value)}>
                      <option value="linear">{t('wellKnown.bg.linear')}</option>
                      <option value="radial">{t('wellKnown.bg.radial')}</option>
                    </select>
                  </span>
                </label>
                {draft.gradient?.type !== 'radial' && range('angle', t('wellKnown.bg.angle', { n: draft.gradient?.angle ?? 135 }), '', 0, 360, 5, draft.gradient?.angle ?? 135, v => setGrad('angle', v), false)}
              </div>
            )}
          </div>
        </section>

        <section className="bgx-right">
          <div className="bgx-bar" ref={barRef}>
            <SearchField className="bgx-search" value={query} onChange={setQuery} label={t('wellKnown.bg.sheet.search')} testId={`${pre}-search`} onKeyDown={onSearchKey} />
            <Segmented label={t('wellKnown.bg.sheet.filters')} value={filter} onChange={setFilter} itemTestId={`${pre}-filter-`}
              options={FILTERS.map(id => ({ id, label: t(`wellKnown.bg.sheet.filter.${id}`) }))} />
          </div>
          <div className="bgx-bar">
            <span className="dk-select-wrap">
              <select className="dk-select" aria-label={t('wellKnown.bg.sheet.sort')} value={sort} data-testid={`${pre}-sort`} onChange={e => setSort(e.target.value)}>
                {SORTS.map(id => <option key={id} value={id}>{t(`wellKnown.bg.sheet.sorts.${id}`)}</option>)}
              </select>
            </span>
            <span className="bgx-count" aria-live="polite" data-testid={`${pre}-count`}>
              {list.status === 'loading' ? t('wellKnown.bg.sheet.loading') : t('wellKnown.bg.sheet.shown', { shown: page.shown, total: page.total })}
            </span>
          </div>

          <div className="bgx-scroll" ref={scrollRef} data-dragging={dragging ? '' : undefined} aria-busy={list.status === 'loading'} {...dragProps}>
            {list.status === 'loading' && (
              <ul className="bgx-grid" aria-hidden="true" data-testid={`${pre}-skeleton`}>
                {Array.from({ length: SKELETONS }, (_, i) => <li key={i} className="bgx-tile bgx-tile--skel"><span className="bgx-thumb" /><span className="bgx-name" /></li>)}
              </ul>
            )}
            {list.status === 'error' && (
              <div className="bgx-empty" role="alert">
                <Icon name="warning" />
                <b>{t('wellKnown.bg.sheet.listFailed')}</b>
                <Button size="sm" onClick={load}>{t('wellKnown.bg.sheet.retry')}</Button>
              </div>
            )}
            {list.status === 'ready' && (
              <div className="bgx-grid" role="listbox" aria-label={t('wellKnown.bg.sheet.gridLabel')} tabIndex={0} data-bg-grid="" data-testid={`${pre}-grid`}
                ref={gridRef} aria-activedescendant={tiles.length ? `${pre}-tile-${Math.min(active, tiles.length - 1)}` : undefined} onKeyDown={onGridKey}>
                {tiles.map((tile, i) => {
                  const isSel = tile.type !== 'upload' && tile.id === selected
                  const isActive = i === Math.min(active, tiles.length - 1)
                  const label = tile.type === 'file' ? tile.item.name : t(`wellKnown.bg.sheet.special.${tile.id}.name`)
                  const sub = tile.type === 'file' ? '' : t(`wellKnown.bg.sheet.special.${tile.id}.sub`)
                  return (
                    <div key={`${tile.type}-${tile.id}`} id={`${pre}-tile-${i}`} role="option" aria-selected={isSel}
                      className={`bgx-tile${tile.type === 'file' ? '' : ` bgx-tile--${tile.type === 'upload' ? 'upload' : 'special'}`}${isActive ? ' is-active' : ''}`}
                      data-kind={tile.type === 'file' ? tile.item.kind : undefined} data-testid={tile.type === 'file' ? `${pre}-pick-${tile.item.name}` : `${pre}-tile-${tile.id}`}
                      aria-label={tile.type === 'file' ? `${label}, ${t(`wellKnown.bg.sheet.kind.${tile.item.kind}`)}` : `${label}. ${sub}`}
                      onClick={() => { setActive(i); pick(tile) }}>
                      {tile.type === 'upload' && <span className="bgx-thumb"><Icon name="cloud-upload" /></span>}
                      {tile.type === 'special' && <SpecialThumb id={tile.id} draft={draft} />}
                      {tile.type === 'file' && <Thumb item={tile.item} io={io} onDuration={onDuration} />}
                      {isSel && <span className="bgx-check" aria-hidden="true"><Icon name="check" /></span>}
                      <span className="bgx-name">{label}</span>
                      {sub && <span className="bgx-sub">{sub}</span>}
                    </div>
                  )
                })}
              </div>
            )}
            {none && <p className="bgx-note" data-testid={`${pre}-nomatch`}>{query.trim() ? t('wellKnown.bg.sheet.noMatch', { q: query.trim() }) : t('wellKnown.bg.sheet.noneHere')}</p>}
            {empty && (
              <div className="bgx-empty" data-testid={`${pre}-empty`}>
                <Icon name="images" />
                <b>{t('wellKnown.bg.sheet.emptyTitle')}</b>
                <span>{t('wellKnown.bg.sheet.emptyHint')}</span>
                <Button size="sm" icon="cloud-upload" onClick={() => fileRef.current?.click()}>{t('wellKnown.bg.sheet.uploadOne')}</Button>
              </div>
            )}
            {page.more && <div className="bgx-more"><div ref={sentinelRef} className="bgx-sentinel" /><Button size="sm" onClick={loadMore} data-testid={`${pre}-more`}>{t('wellKnown.bg.sheet.loadMore')}</Button></div>}
            <div className="bgx-drop" aria-hidden="true"><Icon name="cloud-upload" />{t('wellKnown.bg.sheet.drop')}</div>
          </div>

          <input ref={fileRef} type="file" multiple accept={ACCEPT} hidden data-testid={`${pre}-file`} onChange={e => { upload(e.target.files); e.target.value = '' }} />
          {busy && (
            <Progress busy={busy} label={t('wellKnown.bg.sheet.uploading', { done: busy.done + 1, total: busy.total })} />
          )}
          {note && <p className="bgx-note" role="status" data-testid={`${pre}-note`}>{note}</p>}
          <p className="bgx-keys" aria-hidden="true">
            <span><kbd>←</kbd><kbd>→</kbd><kbd>↑</kbd><kbd>↓</kbd> {t('wellKnown.bg.sheet.keyMove')}</span>
            <span><kbd>{t('wellKnown.bg.sheet.keyEnter')}</kbd> {t('wellKnown.bg.sheet.keyChoose')}</span>
            <span><kbd>/</kbd> {t('wellKnown.bg.sheet.keySearch')}</span>
          </p>
        </section>
      </div>
    </SideSheet>
  )
}
