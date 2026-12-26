/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import Icon from '../Icon'

// Who made a change: { kind: 'auto' } or { kind: 'person', name }. Nothing when
// the server does not say, or names a person who is not in the users list.
export default function Who({ who }) {
  const { t } = useTranslation('changes')
  const name = who?.kind === 'auto' ? t('who.auto') : who?.name
  if (!name) return null
  return <span className="cg-who" data-testid="change-who"><Icon name={who.kind === 'auto' ? 'clock' : 'user'} aria-hidden="true" />{name}</span>
}
