/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The one place picker of LocalAI, drawn by the host. It asks "where should
// this reach you?"; the choice is the permission. Nothing is saved until the
// person confirms, and Cancel changes nothing. It only adds: places are changed
// and removed where the add-on's places are listed.
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import { Button, Callout, EmptyState, LoadError, SearchField, SkeletonRows } from '../ui'
import Icon from '../Icon'
import { chatConnectorsApi } from '../../utils/api'
import { CONNECTIONS_PATH } from '../../utils/connectionsTabs'
import { apiUrl } from '../../utils/basePath'
import { asksWhoAnswers, bindingOf, consentOf, currentPlaces, grantFor, groupPlaces, hasPlace, pickerPlaces, placeLabel, togglePlace, verificationNeed, visiblePlaces } from './placesModel'
import { placeWords } from './words'
import { usePlaces } from './usePlaces'
import { PlaceRow, UnavailableRow } from './PlaceRow'
import PlaceOptions from './PlaceOptions'
import PlaceIssues from './PlaceIssues'
import StaleNotice from './StaleNotice'
import './places.css'

const NEW_CONNECTION = `${CONNECTIONS_PATH}?tab=messaging`
const SEARCH_FROM = 6

// receives: the person adds the places themselves, so they also get the
// messages that name no destination. Not set when an add-on opened the picker.
// saved: an array of the caller that collects what was saved, so that what a
// confirm did before it failed or was left is not lost.
export default function PlacePicker({ addonId, addonTitle, resourceId = '', purposes, current, multiple = false, inbox = true, adding = false, receives = false, saved, onClose, onPicked }) {
  const { t, i18n } = useTranslation('addons')
  const places = usePlaces(addonId, { resourceId, purposes })
  const { data } = places
  const words = placeWords(t)
  const [query, setQuery] = useState('')
  // null until the first read: the current choice then starts the selection.
  const [selected, setSelected] = useState(null)
  const [answers, setAnswers] = useState({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [fixing, setFixing] = useState('')
  const [owners, setOwners] = useState({})
  const own = useRef([])
  const done = saved || own.current
  const alive = useRef(true)
  const name = useId()

  useEffect(() => {
    alive.current = true
    return () => { alive.current = false }
  }, [])
  useEffect(() => {
    if (data && selected === null) setSelected(currentPlaces(data, current, { multiple, inbox }))
  }, [data, selected, current, multiple, inbox])
  // Which add-on serves each connection, for "turn on its add-on".
  useEffect(() => {
    chatConnectorsApi.list()
      .then((r) => setOwners(Object.fromEntries((r?.connectors || []).map((c) => [c.id, c.addon]))))
      .catch(() => {})
  }, [])

  // What the add-on's current choice names, pickable now or not.
  const keep = data ? currentPlaces(data, current, { multiple, inbox }) : []
  const all = data ? pickerPlaces(data, keep, { inbox }) : []
  const listedPlace = (id) => all.find((p) => p.id === id)
  const has = (id) => adding && hasPlace(data, id, receives)
  const picked = (selected || []).filter((id) => !has(id) && (listedPlace(id)?.state === 'ok' || keep.includes(id)))
  const answerOf = (id) => answers[id] || grantFor(data, id)?.answer || 'me'
  const groups = data ? groupPlaces(data, { query, inbox, words, adding, receiving: receives, keep }) : null
  const shown = groups ? Object.values(groups).reduce((n, g) => n + g.length, 0) : 0
  const noConnection = Boolean(data) && data.bindings.length === 0
  const consent = consentOf(data, picked.filter((id) => listedPlace(id)?.state === 'ok'), words)
  const listed = (names) => new Intl.ListFormat(i18n.language, { type: 'conjunction' }).format(names)

  const confirm = async () => {
    setBusy(true); setError('')
    const add = (entry) => { if (!done.some((s) => s.destinationId === entry.destinationId)) done.push(entry) }
    try {
      for (const id of picked) {
        // Closed by the app: nothing more is written.
        if (!alive.current) return
        const place = listedPlace(id)
        if (place.state !== 'ok') {
          const g = grantFor(data, id)
          add({ connectionId: g.connectionId, destinationId: g.destinationId, name: placeLabel(place, data, words) })
          continue
        }
        const next = await places.write({ op: 'put', place: id, answer: answerOf(id), receives })
        add({ connectionId: next.saved.connectionId, destinationId: next.saved.destinationId, name: placeLabel(next.places.find((x) => x.id === id) || place, next, words) })
      }
      if (alive.current) onPicked([...done])
    } catch (e) {
      setError([e.status === 403 ? t('delegation.ownSession') : e.message, done.length ? t('places.partlySaved', { count: done.length }) : ''].filter(Boolean).join(' '))
      setBusy(false)
    }
  }

  const fix = async (key, run) => {
    setFixing(key); setError('')
    try { await run() } catch (e) { setError(e.message) } finally { setFixing('') }
  }
  const choice = (place) => ({ multiple, name, checked: picked.includes(place.id), onPick: () => setSelected(togglePlace(picked, place.id, multiple)) })
  const unavailable = (place) => {
    const bot = bindingOf(data, place.binding)
    const owner = owners[place.binding]
    const action = place.reason === 'off'
      ? <Button size="sm" busy={fixing === place.id} onClick={() => fix(place.id, async () => { await chatConnectorsApi.enable(place.binding); await places.reload() })} data-testid="place-turn-on">{t('places.fix.turnOn')}</Button>
      : place.reason === 'addon_off'
        ? <Button size="sm" icon="external-link" href={apiUrl(`/app/addons${owner ? `?detail=${encodeURIComponent(owner)}` : ''}`)} target="_blank" rel="noreferrer">{t('places.fix.addon')}</Button>
        : <Button size="sm" icon="refresh" onClick={() => places.reload(true)}>{t('places.checkAgain')}</Button>
    const why = { off: 'off', removed: 'removed', no_access: 'noAccess' }[place.reason] || 'addonOff'
    return <UnavailableRow key={place.id} place={place} data={data} action={action} reason={t(`places.why.${why}`, { bot: bot?.name || '' })}
      {...(keep.includes(place.id) ? choice(place) : {})} />
  }
  const row = (place) => (
    <PlaceRow key={place.id} place={place} data={data} {...choice(place)} onTest={places.test}>
      {asksWhoAnswers(place) && (
        <PlaceOptions place={place} label={placeLabel(place, data, words)} binding={bindingOf(data, place.binding)}
          answer={answerOf(place.id)} need={verificationNeed(bindingOf(data, place.binding), answerOf(place.id))}
          disabled={busy} onAnswer={(a) => setAnswers((x) => ({ ...x, [place.id]: a }))} onVerified={() => places.reload()} />
      )}
    </PlaceRow>
  )
  const added = (place) => <PlaceRow key={place.id} place={place} data={data} />
  const group = (key, items, render) => items.length > 0 && (
    <section className="pp-group" key={key} aria-labelledby={`${name}-${key}`} data-testid={`place-group-${key}`}>
      <h3 className="pp-group__title" id={`${name}-${key}`}>{t(`places.group.${key}`)}</h3>
      <ul className="pp-list">{items.map(render)}</ul>
    </section>
  )

  const footer = (
    <>
      {error && <Callout tone="error" role="alert" testId="place-error">{error}</Callout>}
      {(consent.posts.length > 0 || consent.inbox) && (
        <div className="pp-consent" data-testid="place-consent" aria-live="polite">
          <p>
            {consent.posts.length > 0 && t('places.consent.post', { addon: addonTitle, places: listed(consent.posts) })}
            {consent.inbox && ` ${t('places.consent.inbox', { addon: addonTitle })}`}
          </p>
          {consent.unverified.length > 0 && <p className="pp-consent__warn"><Icon name="warning" />{t('places.consent.unverified', { places: listed(consent.unverified) })}</p>}
        </div>
      )}
      <div className="pp-actions">
        <Button variant="ghost" disabled={busy} onClick={onClose} data-testid="place-cancel">{t('catalog.cancel')}</Button>
        <Button variant="primary" busy={busy} disabled={picked.length === 0} onClick={confirm} data-testid="place-confirm">
          {picked.length > 1 ? t('places.useMany', { count: picked.length }) : t('places.useOne')}
        </Button>
      </div>
    </>
  )

  return (
    <SideSheet
      title={t(multiple ? 'places.titleMany' : 'places.title')} description={t('places.intro', { addon: addonTitle })}
      onClose={onClose} closeLabel={t('catalog.close')} testId="place-picker" labelId="place-picker-title" initialFocus="close"
      pending={busy} footClass="pp-foot" footer={footer}
    >
      <div className="pp" aria-busy={places.loading || undefined}>
        {!data && !places.error && <SkeletonRows count={4} label={t('places.loading')} />}
        {!data && places.error && <LoadError message={places.error.message} onRetry={() => places.reload()} />}
        {data && (
          <>
            <StaleNotice places={places} />
            {noConnection && (
              <EmptyState level={3} testId="place-empty" title={t('places.empty.title')} body={t('places.empty.body')}
                actions={(
                  <>
                    <Button variant="primary" size="sm" icon="external-link" href={apiUrl(NEW_CONNECTION)} target="_blank" rel="noreferrer">{t('places.empty.add')}</Button>
                    <Button variant="ghost" size="sm" icon="refresh" onClick={() => places.reload(true)}>{t('places.checkAgain')}</Button>
                  </>
                )} />
            )}
            {!noConnection && all.length === 0 && <p className="pp-hint">{t('places.none')}</p>}
            {visiblePlaces(data, { inbox }).length > SEARCH_FROM && <SearchField value={query} onChange={setQuery} label={t('places.search')} testId="place-search" />}
            {query && shown === 0 && <p className="pp-hint" role="status">{t('places.noMatch', { query })}</p>}
            {group('suggested', groups.suggested, row)}
            {group('other', groups.other, row)}
            {group('unavailable', groups.unavailable, unavailable)}
            {group('added', groups.added, added)}
            <PlaceIssues data={data} busy={places.loading} onRetry={() => places.reload(true)} />
          </>
        )}
      </div>
    </SideSheet>
  )
}
