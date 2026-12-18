/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// One place the add-on has: who answers, the last delivery, a test, its
// options and, when it cannot be used, what fixes that.
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button, StatusChip } from '../ui'
import { apiUrl } from '../../utils/basePath'
import { asksWhoAnswers, bindingOf, placeLabel, verificationNeed } from './placesModel'
import { deliveryWords, placeWords } from './words'
import { useTestSend } from './useTestSend'
import PlaceOptions from './PlaceOptions'

const WHY = { off: 'off', removed: 'removed', no_access: 'noAccess' }

export default function GrantedRow({ grant: g, data, owner, expanded, onExpand, answer, busy, disabled, onTest, onAnswer, onVerified, onRemove, onTurnOn, onRetry }) {
  const { t, i18n } = useTranslation('addons')
  // The grant has its own name and type; the list of places fills the type of a
  // chat that it does not know.
  const place = { id: g.place, binding: g.binding, name: g.name, type: g.type || 'group' }
  const label = placeLabel(place, data, placeWords(t))
  const bot = bindingOf(data, g.binding)
  const need = asksWhoAnswers(place) ? verificationNeed(bot, g.answer) : ''
  const delivery = deliveryWords(g.lastDelivery, t, i18n.language)
  const bad = g.state !== 'ok'
  const test = useTestSend(place.id, label, onTest)
  const line = [asksWhoAnswers(place) ? t('places.answeredBy', { who: t(`places.answer.${g.answer}`) }) : '',
    g.unverified && (place.type === 'channel' || place.type === 'group') ? t('places.mark.unverified') : ''].filter(Boolean).join(' · ')
  return (
    <li className="ao-row ao-row--place" data-testid="granted-place" data-place={g.place}>
      <div className="pp-grant">
        <span className="ao-avatar ao-avatar--square" aria-hidden="true"><Icon name={place.type === 'inbox' ? 'inbox' : bad ? 'plug-off' : 'chat'} /></span>
        <span className="ao-row__text">
          <span className="ao-row__name">
            {label}
            {bad && <StatusChip tone="warn" label={t('places.state.unavailable')} />}
            {!bad && need && need !== 'expiring' && <StatusChip tone="warn" label={t('places.state.verify')} />}
          </span>
          {line && <span className="ao-note">{line}</span>}
          {g.receives !== true && <span className="ao-note" data-testid="granted-no-default">{t('places.noDefault')}</span>}
          {bad && <span className="ao-note ao-warn-text" data-testid="granted-why">{t(`places.why.${WHY[g.reason] || 'addonOff'}`, { bot: bot?.name || '' })}</span>}
          {!bad && need === 'expiring' && <span className="ao-note ao-warn-text">{t('places.state.expiring', { bot: bot?.name })}</span>}
          <span className={`ao-note${g.lastDelivery && !g.lastDelivery.ok ? ' ao-warn-text' : ''}`} data-testid="granted-delivery">{delivery || (place.type === 'inbox' ? '' : t('places.lastNever'))}</span>
          {bad && g.reason !== 'removed' && (
            <span className="pp-grant__fix">
              {g.reason === 'off' && <Button size="sm" disabled={busy} onClick={() => onTurnOn(g.binding)}>{t('places.fix.turnOn')}</Button>}
              {g.reason === 'addon_off' && <Button size="sm" icon="external-link" href={apiUrl(`/app/addons${owner ? `?detail=${encodeURIComponent(owner)}` : ''}`)} target="_blank" rel="noreferrer">{t('places.fix.addon')}</Button>}
              {g.reason === 'no_access' && <Button size="sm" icon="refresh" disabled={busy} onClick={onRetry}>{t('places.checkAgain')}</Button>}
            </span>
          )}
          {!bad && place.type !== 'inbox' && test.result}
        </span>
        <span className="pp-grant__actions">
          {!bad && place.type !== 'inbox' && test.button}
          {g.reason === 'removed'
            ? <Button size="sm" variant="danger-ghost" disabled={busy} onClick={() => onRemove(g)} data-testid="place-remove">{t('places.remove.action')}</Button>
            : (
              <Button size="sm" variant="ghost" iconEnd={expanded ? 'chevron-up' : 'chevron-down'} aria-expanded={expanded}
                aria-label={t('places.manageNamed', { place: label })} onClick={onExpand} data-testid="granted-manage">{t('places.manage')}</Button>
            )}
        </span>
      </div>
      {expanded && (
        <div className="pp-grant__options">
          <PlaceOptions place={place} label={label} binding={bot} answer={answer || g.answer} need={need} disabled={busy || disabled}
            onAnswer={(a) => onAnswer(g, a)} onVerified={onVerified} onRemove={() => onRemove(g)} />
        </div>
      )}
    </li>
  )
}
