/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Tag } from '../ui'
import { bindingOf, grantFor, markers, placeLabel } from './placesModel'
import { deliveryWords, placeWords } from './words'

const ICON = { channel: 'chat', group: 'users', own: 'user', direct: 'user', inbox: 'inbox' }

function RowText({ place, data, id }) {
  const { t, i18n } = useTranslation('addons')
  const grant = grantFor(data, place.id)
  const delivery = deliveryWords(grant?.lastDelivery, t, i18n.language)
  const kind = bindingOf(data, place.binding)?.kind
  return (
    <span className="pp-row__text">
      <span className="pp-row__name" id={id}>{placeLabel(place, data, placeWords(t))}</span>
      <span className="pp-row__meta" id={`${id}-meta`}>
        {kind && <span className="pp-row__kind">{kind}</span>}
        {place.granted && <Tag tone="ok" icon="check">{t('places.added')}</Tag>}
        {markers(place).map((m) => <Tag key={m} tone={m === 'direct' ? undefined : 'warn'}>{t(`places.mark.${m}`)}</Tag>)}
        {delivery && <span className={grant.lastDelivery.ok ? '' : 'pp-bad'}>{delivery}</span>}
      </span>
    </span>
  )
}

// A place that can be picked. The options of a picked one (children) sit under
// it, so the answer and the test are beside what they are about.
export function PlaceRow({ place, data, multiple, name, checked, locked, onPick, children }) {
  const id = useId()
  return (
    <li className="pp-row" data-selected={checked || undefined} data-testid="place-row" data-place={place.id} data-locked={locked || undefined}>
      <label className="pp-row__pick">
        <input type={multiple ? 'checkbox' : 'radio'} className={multiple ? 'dk-check' : 'dk-radio'} name={name} checked={checked || locked}
          disabled={locked} onChange={onPick} aria-labelledby={id} aria-describedby={`${id}-meta`} />
        <span className="pp-row__icon" aria-hidden="true"><Icon name={ICON[place.type] || 'chat'} /></span>
        <RowText place={place} data={data} id={id} />
      </label>
      {checked && children && <div className="pp-row__options">{children}</div>}
    </li>
  )
}

// A place that cannot be picked now: why, and the one thing that fixes it.
export function UnavailableRow({ place, data, reason, action }) {
  const id = useId()
  return (
    <li className="pp-row pp-row--off" data-testid="place-unavailable" data-place={place.id}>
      <div className="pp-row__pick">
        <span className="pp-row__icon" aria-hidden="true"><Icon name="plug-off" /></span>
        <RowText place={place} data={data} id={id} />
        {action}
      </div>
      <p className="pp-row__why">{reason}</p>
    </li>
  )
}
