/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Switch, Tag } from '../../ui'
import { savedChannels } from '../../places/placesModel'

// The default delivery of one add-on on one connection, and the channels saved
// for it before places existed. New channels are chosen as places; a saved one
// can be removed, and a paused one confirmed again, which makes it a place.
export default function DestinationFields({ binding, grant, disabled, onChange, places }) {
  const { t } = useTranslation('addons')
  const note = useId()
  const [busy, setBusy] = useState('')
  const [failed, setFailed] = useState('')
  const chat = binding.notifyLabel || binding.notifyUsing?.chat
  const saved = savedChannels(places?.data, binding.channels, binding.id, grant.channels || [])
  const confirm = async (channel) => {
    setBusy(channel.id); setFailed('')
    try { await places.write({ op: 'put', place: channel.place, receives: true }) } catch (e) { setFailed(e.message) } finally { setBusy('') }
  }
  return (
    <fieldset className="ao-choices ao-destinations" disabled={disabled}>
      <legend>{t('connections.delivery', { name: binding.name || binding.kind })}</legend>
      <label className="ao-choice">
        <Switch checked={grant.default} describedBy={note} onChange={value => onChange({ default: value })} testId="connection-default" />
        {t('connections.useDefault')}
      </label>
      <span className="ao-note" id={note}>{t('connections.defaultHelp')}</span>
      {chat && <span className="ao-note">{t('connections.defaultChat', { chat })}</span>}
      {!binding.notifyChat && <span className={grant.default ? 'ao-note ao-warn-text' : 'ao-note'}>{t('connections.noDefault')}</span>}
      {saved.length > 0 && (
        <>
          <span className="ao-row__name">{t('places.saved.title')}</span>
          <ul className="ao-rows">
            {saved.map(c => (
              <li key={c.id} className="ao-row ao-row--saved" data-testid="saved-channel" data-paused={c.paused || undefined}>
                <span className="ao-row__text">
                  <span className="ao-row__name">{c.label}{c.paused && <Tag tone="warn">{t('places.saved.paused')}</Tag>}</span>
                  {c.paused && <span className="ao-note ao-warn-text">{t(c.place || !places?.data ? 'places.saved.pausedHelp' : 'places.saved.unknownHelp')}</span>}
                </span>
                {c.paused && c.place && <Button size="sm" busy={busy === c.id} onClick={() => confirm(c)} data-testid="saved-channel-confirm">{t('places.saved.confirm')}</Button>}
                <Button size="sm" variant="ghost" icon="close" onClick={() => onChange({ channels: grant.channels.filter(id => id !== c.id) })}
                  aria-label={t('places.remove.named', { place: c.label })} data-testid="saved-channel-remove" />
              </li>
            ))}
          </ul>
          {saved.some(c => c.paused && c.place) && <span className="ao-note">{t('places.saved.confirmNow')}</span>}
        </>
      )}
      {failed && <span className="ao-note ao-warn-text" role="alert">{failed}</span>}
    </fieldset>
  )
}
