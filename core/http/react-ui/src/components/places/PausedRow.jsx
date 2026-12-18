/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// A channel saved before places existed that its connection no longer allows.
// Nothing is sent there until the person confirms it, which makes it a place.
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'
import { Button, Tag } from '../ui'
import { bindingOf, channelName, placeLabel } from './placesModel'
import { placeWords } from './words'

export default function PausedRow({ channel: c, data, busy, onConfirm, onRemove }) {
  const { t } = useTranslation('addons')
  const listed = data.places.find((p) => p.id === c.place)
  const label = listed ? placeLabel(listed, data, placeWords(t)) : [c.label === c.id ? c.id : channelName(c.label), bindingOf(data, c.binding)?.name].filter(Boolean).join(' · ')
  return (
    <li className="ao-row ao-row--place" data-testid="paused-place">
      <div className="pp-grant pp-grant--paused">
        <span className="ao-avatar ao-avatar--square" aria-hidden="true"><Icon name="pause" /></span>
        <span className="ao-row__text">
          <span className="ao-row__name">{label}<Tag tone="warn">{t('places.saved.paused')}</Tag></span>
          <span className="ao-note">{t(c.place ? 'places.saved.pausedHelp' : 'places.saved.unknownHelp')}</span>
        </span>
        <span className="pp-grant__actions">
          {c.place && <Button size="sm" disabled={busy} onClick={() => onConfirm(c)} aria-label={t('places.saved.confirmNamed', { place: label })} data-testid="paused-confirm">{t('places.saved.confirm')}</Button>}
          <Button size="sm" variant="danger-ghost" disabled={busy} onClick={() => onRemove(c)} aria-label={t('places.remove.named', { place: label })} data-testid="paused-remove">{t('places.remove.action')}</Button>
        </span>
      </div>
    </li>
  )
}
