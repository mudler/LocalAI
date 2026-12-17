/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Tag } from '../ui'
import { bindingOf, grantFor, markers, placeLabel } from './placesModel'
import { deliveryWords, placeWords } from './words'
import { useTestSend } from './useTestSend'

const ICON = { channel: 'chat', group: 'users', own: 'user', direct: 'user', inbox: 'inbox' }

function RowText({ place, data, id, added }) {
  const { t, i18n } = useTranslation('addons')
  const grant = grantFor(data, place.id)
  const delivery = deliveryWords(grant?.lastDelivery, t, i18n.language)
  const kind = bindingOf(data, place.binding)?.kind
  return (
    <span className="pp-row__text">
      <span className="pp-row__name" id={id}>{placeLabel(place, data, placeWords(t))}</span>
      <span className="pp-row__meta" id={`${id}-meta`}>
        {kind && <span className="pp-row__kind">{kind}</span>}
        {added && grant && <Tag tone="ok" icon="check">{t('places.added')}</Tag>}
        {markers(place).map((m) => (m === 'unverified'
          ? <span key={m}>{t(`places.mark.${m}`)}</span>
          : <Tag key={m} tone={m === 'strangers' ? 'warn' : undefined}>{t(`places.mark.${m}`)}</Tag>))}
        {delivery && <span className={grant.lastDelivery.ok ? '' : 'pp-bad'}>{delivery}</span>}
      </span>
    </span>
  )
}

function Head({ place, data, multiple, name, checked, onPick, added, test, id }) {
  const icon = <span className="pp-row__icon" aria-hidden="true"><Icon name={ICON[place.type] || 'chat'} /></span>
  return (
    <div className="pp-row__head">
      {onPick
        ? (
          <label className="pp-row__pick">
            <input type={multiple ? 'checkbox' : 'radio'} className={multiple ? 'dk-check' : 'dk-radio'} name={name} checked={checked}
              onChange={onPick} aria-labelledby={id} aria-describedby={`${id}-meta`} />
            {icon}
            <RowText place={place} data={data} id={id} added={added} />
          </label>
        )
        : <div className="pp-row__pick">{icon}<RowText place={place} data={data} id={id} /></div>}
      {test}
    </div>
  )
}

function TestedHead({ place, label, onTest, ...props }) {
  const test = useTestSend(place.id, label, onTest)
  return (
    <>
      <Head place={place} {...props} test={test.button} />
      <div className="pp-row__result">{test.result}</div>
    </>
  )
}

// A place of the list. With onPick it can be chosen; without, it is only shown
// (the add-on has it already). The options of a picked one (children) sit
// under it, and its test beside its title.
export function PlaceRow({ place, data, multiple, name, checked, onPick, onTest, children }) {
  const id = useId()
  const { t } = useTranslation('addons')
  const props = { place, data, multiple, name, checked, onPick, id, added: true }
  return (
    <li className="pp-row" data-selected={checked || undefined} data-testid="place-row" data-place={place.id}>
      {checked && onTest && place.type !== 'inbox'
        ? <TestedHead {...props} label={placeLabel(place, data, placeWords(t))} onTest={onTest} />
        : <Head {...props} />}
      {checked && children && <div className="pp-row__options">{children}</div>}
    </li>
  )
}

// A place that cannot be picked now: why, and the one thing that fixes it,
// under its title at every width. One that the add-on's current choice names
// stays chosen until the person takes it out.
export function UnavailableRow({ place, data, reason, action, multiple, name, checked, onPick }) {
  const id = useId()
  return (
    <li className="pp-row pp-row--off" data-testid="place-unavailable" data-place={place.id}>
      <div className="pp-row__head">
        {onPick
          ? (
            <label className="pp-row__pick">
              <input type={multiple ? 'checkbox' : 'radio'} className={multiple ? 'dk-check' : 'dk-radio'} name={name} checked={checked}
                onChange={onPick} aria-labelledby={id} aria-describedby={`${id}-meta`} />
              <span className="pp-row__icon" aria-hidden="true"><Icon name="plug-off" /></span>
              <RowText place={place} data={data} id={id} />
            </label>
          )
          : (
            <div className="pp-row__pick">
              <span className="pp-row__icon" aria-hidden="true"><Icon name="plug-off" /></span>
              <RowText place={place} data={data} id={id} />
            </div>
          )}
      </div>
      <div className="pp-row__options pp-row__why" data-bare={onPick ? undefined : true}>
        <p>{reason}</p>
        {action}
      </div>
    </li>
  )
}
