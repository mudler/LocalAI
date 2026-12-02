/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, SearchField } from '../ui'
import { modelsApi } from '../../utils/api'
import { entriesOfGallery, parseGalleryEntry } from '../../utils/modelUpdates'
import './model-updates.css'

const ENTRY_LIMIT = 40
const SEARCH_DELAY_MS = 250

// The inline control to name the gallery and the entry a model came from. The
// Updates row and the Models inspector draw this one component, fed by the
// same useModelUpgradeActions state:
//   - a gallery from the configured ones (GET /models/galleries),
//   - an entry from a searchable list of that gallery (GET /api/models, which
//     has no gallery filter: the page is searched and cut to the gallery),
//   - or "gallery@entry" typed by hand, which wins when it is not empty.
// The candidates of a refused adoption come first; a single one is selected. `confirm({ gallery, entry })` resolves or rejects with the API
// error, which is shown here and keeps the picker open for another try.
export default function ModelAdoptPicker({ row, candidates = [], confirm, onClose }) {
  const { t } = useTranslation('updates')
  const [galleries, setGalleries] = useState([])
  // The gallery is filled in when the candidates agree on one; with several the
  // list shows every candidate until the person narrows it. One candidate is
  // selected; with several the person chooses.
  const [gallery, setGallery] = useState(() => {
    const names = [...new Set(candidates.map(c => c.gallery).filter(Boolean))]
    return names.length === 1 ? names[0] : ''
  })
  const [search, setSearch] = useState('')
  const [found, setFound] = useState([])
  const [loading, setLoading] = useState(false)
  const [choice, setChoice] = useState(candidates.length === 1 ? candidates[0].id : '')
  const [free, setFree] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    modelsApi.galleries()
      .then((list) => { if (alive) setGalleries((Array.isArray(list) ? list : []).map(g => g && g.name).filter(Boolean)) })
      .catch(() => { if (alive) setGalleries([]) })
    return () => { alive = false }
  }, [])

  // The entries of the gallery that match the search. Without a search the
  // listing is asked for the gallery name, which it matches too.
  useEffect(() => {
    if (!gallery) { setFound([]); return undefined }
    let alive = true
    setLoading(true)
    const timer = setTimeout(() => {
      modelsApi.list({ term: search.trim() || gallery, items: ENTRY_LIMIT })
        .then((listing) => { if (alive) setFound(entriesOfGallery(listing, gallery)) })
        .catch(() => { if (alive) setFound([]) })
        .finally(() => { if (alive) setLoading(false) })
    }, search ? SEARCH_DELAY_MS : 0)
    return () => { alive = false; clearTimeout(timer) }
  }, [gallery, search])

  const galleryNames = useMemo(() => [...new Set([...galleries, ...candidates.map(c => c.gallery).filter(Boolean)])], [galleries, candidates])
  // The candidates of the chosen gallery first, then the found entries.
  const options = useMemo(() => {
    const out = []
    const seen = new Set()
    const add = (o) => { if (!seen.has(o.id)) { seen.add(o.id); out.push(o) } }
    for (const c of candidates) if (!gallery || c.gallery === gallery) add({ id: c.id, gallery: c.gallery, entry: c.entry, candidate: true })
    for (const f of found) add({ id: `${f.gallery}@${f.entry}`, gallery: f.gallery, entry: f.entry, candidate: false })
    return out
  }, [candidates, found, gallery])

  const typed = parseGalleryEntry(free)
  const picked = typed || options.find(o => o.id === choice) || null
  const ready = Boolean(picked && picked.entry)

  const submit = async () => {
    if (!ready || pending) return
    setPending(true)
    setError('')
    try {
      await confirm({ gallery: picked.gallery, entry: picked.entry })
    } catch (e) {
      setError(t('model.adopt.failed', { message: (e && e.message) || t('row.noReason') }))
      setPending(false)
    }
  }

  const idBase = `mu-pick-${row.id}`
  return (
    <div className="mu-picker" role="group" aria-label={t('model.adopt.title', { name: row.name })} data-testid="model-adopt-picker" data-name={row.name}>
      <p className="mu-note">{t(candidates.length > 0 ? 'model.adopt.intro' : 'model.adopt.introNone')}</p>
      <div className="mu-picker__fields">
        <label className="mu-picker__field" htmlFor={`${idBase}-gallery`}>
          <span className="mu-key__label">{t('model.adopt.galleryLabel')}</span>
          <select id={`${idBase}-gallery`} className="dk-select" value={gallery} disabled={pending} onChange={(e) => { setGallery(e.target.value); setChoice('') }} data-testid="model-adopt-gallery">
            <option value="">{t('model.adopt.galleryAny')}</option>
            {galleryNames.map(g => <option key={g} value={g}>{g}</option>)}
          </select>
        </label>
        <SearchField value={search} onChange={setSearch} label={t('model.adopt.search')} disabled={pending || !gallery} testId="model-adopt-search" />
      </div>
      <fieldset className="mu-adopt" disabled={pending}>
        <legend className="mu-title">{t('model.adopt.legend', { count: options.length })}</legend>
        {options.map(o => (
          <label key={o.id} className="mu-adopt__opt" data-testid="model-adopt-option" data-candidate={o.id}>
            <input type="radio" name={`${idBase}-entry`} value={o.id} checked={!typed && choice === o.id} onChange={() => { setChoice(o.id); setFree('') }} />
            <span className="mu-key__text">
              <span className="mu-key__label">{o.entry}</span>
              <span className="mu-note">{t('model.adopt.gallery', { gallery: o.gallery })}{o.candidate ? ` · ${t('model.adopt.match')}` : ''}</span>
            </span>
          </label>
        ))}
        {options.length === 0 && <p className="mu-note" data-testid="model-adopt-empty">{loading ? t('model.adopt.loading') : t(gallery ? 'model.adopt.none' : 'model.adopt.pickGallery')}</p>}
      </fieldset>
      <label className="mu-picker__field" htmlFor={`${idBase}-free`}>
        <span className="mu-key__label">{t('model.adopt.freeLabel')}</span>
        <input id={`${idBase}-free`} className="dk-input" value={free} disabled={pending} placeholder={t('model.adopt.freePlaceholder')} onChange={(e) => setFree(e.target.value)} data-testid="model-adopt-free" />
      </label>
      <p className="mu-note">{t('model.adopt.after')}</p>
      {error && <Callout tone="error" role="alert" testId="model-adopt-error">{error}</Callout>}
      <div className="hstack">
        <Button size="sm" variant="ghost" onClick={onClose} disabled={pending} data-testid="model-adopt-cancel">{t('node.cancel')}</Button>
        <Button size="sm" variant="primary" icon="link" busy={pending} disabled={pending || !ready} onClick={submit} data-testid="model-adopt-confirm">{t('model.action.adopt')}</Button>
      </div>
    </div>
  )
}
