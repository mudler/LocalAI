/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// The places an add-on may post to, on its page and in its setup panel, with
// the way to choose more. Every change here applies at once.
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import ConfirmDialog from '../ConfirmDialog'
import { Button, Callout, EmptyState, LoadError, SkeletonRows, StatusChip } from '../ui'
import { chatConnectorsApi } from '../../utils/api'
import { asksWhoAnswers, bindingOf, placeLabel, verificationNeed } from './placesModel'
import { deliveryWords, placeWords } from './words'
import PlaceOptions from './PlaceOptions'
import PlacePicker from './PlacePicker'
import '../addons/page/addonpage.css'
import './places.css'

export default function GrantedPlaces({ places, addonId, addonTitle, disabled, onChanged, headingLevel = 3 }) {
  const { t, i18n } = useTranslation('addons')
  const { data, error } = places
  const [picking, setPicking] = useState(false)
  const [open, setOpen] = useState('')
  const [removing, setRemoving] = useState(null)
  const [failed, setFailed] = useState('')
  const [busy, setBusy] = useState(false)
  // The answer just picked, shown while it is being saved.
  const [picked, setPicked] = useState({})
  const heading = useId()
  const words = placeWords(t)
  const Heading = `h${headingLevel}`

  const write = async (call) => {
    setBusy(true); setFailed('')
    try {
      const next = await places.write(call)
      onChanged?.(next)
    } catch (e) {
      setFailed(e.status === 403 ? t('delegation.ownSession') : e.message)
    } finally {
      setBusy(false)
    }
  }
  const turnOn = async (binding) => {
    setBusy(true); setFailed('')
    try { await chatConnectorsApi.enable(binding); await places.reload() } catch (e) { setFailed(e.message) } finally { setBusy(false) }
  }

  const row = (g) => {
    // The grant has its own name and type; the list of places fills the type
    // of a chat that it does not know.
    const place = { id: g.place, binding: g.binding, name: g.name, type: g.type || 'group' }
    const label = placeLabel(place, data, words)
    const bot = bindingOf(data, g.binding)
    const need = asksWhoAnswers(place) ? verificationNeed(bot, g.answer) : ''
    const delivery = deliveryWords(g.lastDelivery, t, i18n.language)
    const bad = g.state !== 'ok'
    const expanded = open === g.destinationId
    return (
      <li key={g.destinationId} className="ao-row ao-row--place" data-testid="granted-place" data-place={g.place}>
        <div className="pp-grant">
          <span className="ao-avatar ao-avatar--square" aria-hidden="true"><Icon name={place.type === 'inbox' ? 'inbox' : bad ? 'plug-off' : 'chat'} /></span>
          <span className="ao-row__text">
            <span className="ao-row__name">
              {label}
              {bad && <StatusChip tone="warn" label={t('places.state.unavailable')} />}
              {!bad && need && need !== 'expiring' && <StatusChip tone="warn" label={t('places.state.verify')} />}
            </span>
            <span className="ao-note">
              {[asksWhoAnswers(place) ? t('places.answeredBy', { who: t(`places.answer.${g.answer}`) }) : '', g.unverified && (place.type === 'channel' || place.type === 'group') ? t('places.mark.unverified') : ''].filter(Boolean).join(' · ')}
            </span>
            {bad && <span className="ao-note ao-warn-text" data-testid="granted-why">{t(`places.why.${g.reason === 'off' ? 'off' : g.reason === 'removed' ? 'removed' : g.reason === 'no_access' ? 'noAccess' : 'addonOff'}`, { bot: bot?.name || '' })}</span>}
            {!bad && need === 'expiring' && <span className="ao-note ao-warn-text">{t('places.state.expiring', { bot: bot?.name })}</span>}
            <span className={`ao-note${g.lastDelivery && !g.lastDelivery.ok ? ' ao-warn-text' : ''}`} data-testid="granted-delivery">{delivery || (place.type === 'inbox' ? '' : t('places.lastNever'))}</span>
          </span>
          <span className="pp-grant__actions">
            {g.reason === 'off' && <Button size="sm" disabled={busy} onClick={() => turnOn(g.binding)}>{t('places.fix.turnOn')}</Button>}
            {g.reason === 'removed'
              ? <Button size="sm" variant="danger-ghost" disabled={busy} onClick={() => setRemoving(g)} data-testid="place-remove">{t('places.remove.action')}</Button>
              : (
                <Button size="sm" variant="ghost" iconEnd={expanded ? 'chevron-up' : 'chevron-down'} aria-expanded={expanded}
                  aria-label={t('places.manageNamed', { place: label })} onClick={() => setOpen(expanded ? '' : g.destinationId)} data-testid="granted-manage">{t('places.manage')}</Button>
              )}
          </span>
        </div>
        {expanded && (
          <div className="pp-grant__options">
            <PlaceOptions place={place} label={label} binding={bot} grant={g} answer={picked[g.destinationId] || g.answer} need={need} disabled={busy || disabled}
              onAnswer={async (answer) => {
                setPicked({ [g.destinationId]: answer })
                await write({ op: 'put', place: g.place, answer })
                setPicked({})
              }} onTest={places.test}
              onVerified={() => places.reload()} onRemove={() => setRemoving(g)} />
          </div>
        )}
      </li>
    )
  }

  return (
    <div className="pp-granted" data-testid="granted-places" aria-labelledby={heading} role="group">
      <div className="pp-granted__head">
        <div>
          <Heading className="pp-granted__title" id={heading}>{t('places.granted.title')}</Heading>
          <p className="ao-note">{t('places.granted.note')}</p>
        </div>
        {data && <Button size="sm" icon="plus" disabled={disabled} onClick={() => setPicking(true)} data-testid="choose-places">{t('places.granted.choose')}</Button>}
      </div>
      {!data && !error && <SkeletonRows count={2} label={t('places.loading')} />}
      {!data && error && <LoadError message={error.message} onRetry={() => places.reload()} />}
      {data && data.grants.length === 0 && (
        <EmptyState variant="unavailable" level={Math.min(6, headingLevel + 1)} testId="granted-empty"
          title={t('places.granted.emptyTitle')} body={t(data.bindings.length ? 'places.granted.emptyBody' : 'places.granted.emptyNoConnection')} />
      )}
      {data && data.grants.length > 0 && <ul className="ao-rows">{data.grants.map(row)}</ul>}
      {failed && <Callout tone="error" role="alert">{failed}</Callout>}
      {picking && (
        <PlacePicker addonId={addonId} addonTitle={addonTitle} multiple inbox adding
          onClose={() => { setPicking(false); places.reload().then((n) => n && onChanged?.(n)) }}
          onPicked={() => { setPicking(false); places.reload().then((n) => n && onChanged?.(n)) }} />
      )}
      {removing && (
        <ConfirmDialog
          open danger title={t('places.remove.title')} message={t('places.remove.message', { addon: addonTitle })}
          confirmLabel={t('places.remove.confirm')} cancelLabel={t('catalog.cancel')}
          onCancel={() => setRemoving(null)}
          onConfirm={() => { const g = removing; setRemoving(null); write({ op: 'delete', destinationId: g.destinationId }) }}
        />
      )}
    </div>
  )
}
