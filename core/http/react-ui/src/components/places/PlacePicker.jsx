/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The one place picker of LocalAI, drawn by the host. It asks "where should
// this reach you?"; the choice is the permission. Nothing is saved until the
// person confirms, and Cancel changes nothing.
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import SideSheet from '../SideSheet'
import ConfirmDialog from '../ConfirmDialog'
import { Button, Callout, EmptyState, LoadError, SearchField, SkeletonRows } from '../ui'
import { chatConnectorsApi } from '../../utils/api'
import { CONNECTIONS_PATH } from '../../utils/connectionsTabs'
import { apiUrl } from '../../utils/basePath'
import { asksWhoAnswers, bindingOf, consentOf, currentPlaces, grantFor, groupPlaces, placeLabel, togglePlace, verificationNeed, visiblePlaces } from './placesModel'
import { placeWords } from './words'
import { usePlaces } from './usePlaces'
import { PlaceRow, UnavailableRow } from './PlaceRow'
import PlaceOptions from './PlaceOptions'
import PlaceIssues from './PlaceIssues'
import './places.css'

const NEW_CONNECTION = `${CONNECTIONS_PATH}?tab=messaging`
const SEARCH_FROM = 6

export default function PlacePicker({ addonId, addonTitle, resourceId = '', purposes, current, multiple = false, inbox = true, adding = false, onClose, onPicked }) {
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
  const [removing, setRemoving] = useState(null)
  const [owners, setOwners] = useState({})
  const name = useId()

  useEffect(() => {
    if (data && selected === null) setSelected(currentPlaces(data, current, { multiple, inbox }))
  }, [data, selected, current, multiple, inbox])
  // Which add-on serves each connection, for "turn on its add-on".
  useEffect(() => {
    chatConnectorsApi.list()
      .then((r) => setOwners(Object.fromEntries((r?.connectors || []).map((c) => [c.id, c.addon]))))
      .catch(() => {})
  }, [])

  // With `adding`, a place the add-on has stays as it is: it is shown checked
  // and is changed or removed where the granted places are listed.
  const has = (id) => adding && Boolean(grantFor(data, id))
  const picked = (selected || []).filter((id) => !has(id) && visiblePlaces(data, { inbox }).some((p) => p.id === id && p.state === 'ok'))
  const answerOf = (id) => answers[id] || grantFor(data, id)?.answer || 'me'
  const all = visiblePlaces(data, { inbox })
  const groups = data ? groupPlaces(data, { query, inbox, words }) : null
  const shown = groups ? groups.suggested.length + groups.other.length + groups.unavailable.length : 0
  const noConnection = Boolean(data) && data.bindings.length === 0
  const consent = consentOf(data, picked, words)
  const listed = (names) => new Intl.ListFormat(i18n.language, { type: 'conjunction' }).format(names)

  const confirm = async () => {
    setBusy(true); setError('')
    const saved = []
    try {
      for (const id of picked) {
        const next = await places.write({ op: 'put', place: id, answer: answerOf(id) })
        const p = next.places.find((x) => x.id === id) || data.places.find((x) => x.id === id)
        saved.push({ connectionId: next.saved.connectionId, destinationId: next.saved.destinationId, name: placeLabel(p, next, words) })
      }
      onPicked(saved)
    } catch (e) {
      setError([e.status === 403 ? t('delegation.ownSession') : e.message, saved.length ? t('places.partlySaved', { count: saved.length }) : ''].filter(Boolean).join(' '))
      setBusy(false)
    }
  }

  const fix = async (key, run) => {
    setFixing(key); setError('')
    try { await run() } catch (e) { setError(e.message) } finally { setFixing('') }
  }
  const unavailable = (place) => {
    const bot = bindingOf(data, place.binding)
    const action = place.reason === 'off'
      ? <Button size="sm" busy={fixing === place.id} onClick={() => fix(place.id, async () => { await chatConnectorsApi.enable(place.binding); await places.reload() })} data-testid="place-turn-on">{t('places.fix.turnOn')}</Button>
      : <Button size="sm" icon="external-link" href={apiUrl(`/app/addons${owners[place.binding] ? `?detail=${encodeURIComponent(owners[place.binding])}` : ''}`)} target="_blank" rel="noreferrer">{t('places.fix.addon')}</Button>
    return <UnavailableRow key={place.id} place={place} data={data} action={action} reason={t(`places.why.${place.reason === 'off' ? 'off' : 'addonOff'}`, { bot: bot?.name })} />
  }
  const row = (place) => (
    <PlaceRow key={place.id} place={place} data={data} multiple={multiple} name={name} checked={picked.includes(place.id)} locked={has(place.id)}
      onPick={() => setSelected(togglePlace(picked, place.id, multiple))}>
      {(asksWhoAnswers(place) || place.type !== 'inbox' || grantFor(data, place.id)) && (
        <PlaceOptions place={place} label={placeLabel(place, data, words)} binding={bindingOf(data, place.binding)} grant={grantFor(data, place.id)}
          answer={answerOf(place.id)} need={asksWhoAnswers(place) ? verificationNeed(bindingOf(data, place.binding), answerOf(place.id)) : ''}
          disabled={busy} onAnswer={(a) => setAnswers((x) => ({ ...x, [place.id]: a }))} onTest={places.test}
          onVerified={() => places.reload()} onRemove={() => setRemoving(grantFor(data, place.id))} />
      )}
    </PlaceRow>
  )
  const group = (key, items, render) => items.length > 0 && (
    <section className="pp-group" key={key} aria-labelledby={`${name}-${key}`} data-testid={`place-group-${key}`}>
      <h3 className="pp-group__title" id={`${name}-${key}`}>{t(`places.group.${key}`)}</h3>
      <ul className="pp-list">{items.map(render)}</ul>
    </section>
  )

  const footer = (
    <>
      {picked.length > 0 && (
        <div className="pp-consent" data-testid="place-consent" aria-live="polite">
          <p>
            {consent.posts.length > 0 && t('places.consent.post', { addon: addonTitle, places: listed(consent.posts) })}
            {consent.inbox && ` ${t('places.consent.inbox', { addon: addonTitle })}`}
          </p>
          {consent.unverified.length > 0 && <p className="pp-consent__warn">{t('places.consent.unverified', { places: listed(consent.unverified) })}</p>}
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
            {all.length > SEARCH_FROM && <SearchField value={query} onChange={setQuery} label={t('places.search')} testId="place-search" />}
            {query && shown === 0 && <p className="pp-hint" role="status">{t('places.noMatch', { query })}</p>}
            {group('suggested', groups.suggested, row)}
            {group('other', groups.other, row)}
            {group('unavailable', groups.unavailable, unavailable)}
            <PlaceIssues data={data} busy={places.loading} onRetry={() => places.reload(true)} />
            {error && <Callout tone="error" role="alert" testId="place-error">{error}</Callout>}
          </>
        )}
      </div>
      {removing && (
        <ConfirmDialog
          open danger title={t('places.remove.title')} message={t('places.remove.message', { addon: addonTitle })}
          confirmLabel={t('places.remove.confirm')} cancelLabel={t('catalog.cancel')}
          onCancel={() => setRemoving(null)}
          onConfirm={() => {
            const g = removing
            setRemoving(null)
            setSelected((s) => (s || []).filter((id) => id !== g.place))
            fix('remove', () => places.write({ op: 'delete', destinationId: g.destinationId }))
          }}
        />
      )}
    </SideSheet>
  )
}
