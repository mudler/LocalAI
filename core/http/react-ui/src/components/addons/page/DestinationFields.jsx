/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Switch } from '../../ui'
import { destinationChoices } from '../../../addons/delegationModel'

// These are permissions for one add-on. The connection's own notification
// chat can only be changed through Messaging.
export default function DestinationFields({ binding, grant, disabled, onChange }) {
  const { t } = useTranslation('addons')
  const note = useId()
  const choices = destinationChoices(binding, grant)
  const chat = binding.notifyLabel || binding.notifyUsing?.chat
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
      <span className="ao-row__name">{t('connections.channels')}</span>
      <span className="ao-note">{t(choices.some(c => !c.unavailable) ? 'connections.channelsHelp' : 'connections.noChannels')}</span>
      {choices.map(c => (
        <label key={c.id} className="dk-choice ao-choice">
          <input type="checkbox" className="dk-check" checked={c.selected} disabled={disabled || (!binding.enabled && !c.selected)}
            onChange={e => onChange({ channels: e.target.checked ? [...grant.channels, c.id] : grant.channels.filter(id => id !== c.id) })} />
          <span className={c.unavailable ? 'ao-warn-text' : ''}>{c.unavailable ? t('connections.stale', { channel: c.label }) : c.label}</span>
        </label>
      ))}
    </fieldset>
  )
}
