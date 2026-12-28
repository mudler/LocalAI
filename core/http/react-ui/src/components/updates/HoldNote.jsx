/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Callout } from '../ui'

// Said before a person updates a held backend or model: why it is held, and
// that this update ends the hold.
export default function HoldNote({ byRollback }) {
  const { t } = useTranslation('updates')
  return <Callout tone="warn" testId="update-hold-note">{t(byRollback ? 'review.holdRollback' : 'review.holdPerson')}</Callout>
}
