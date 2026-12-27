/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'

const ICON = { person: 'user', assistant: 'sparkles', api_key: 'key', auto: 'clock', addon: 'puzzle' }

// Who made a change, as whoOf gives it: a person by name, or the Assistant, an
// API key or an add-on with the account it acted for. Nothing when the server
// does not say, or names a person who is not in the users list.
export default function Who({ who }) {
  const { t } = useTranslation('changes')
  const label = who && who.kind !== 'person' ? t(`who.${who.kind}`) : ''
  const name = label && who.name ? t('who.for', { who: label, name: who.name }) : label || who?.name
  if (!name) return null
  return <span className="cg-who" data-testid="change-who" data-who={who.kind}><Icon name={ICON[who.kind]} aria-hidden="true" />{name}</span>
}
