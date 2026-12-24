/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// A read that failed after the first: what is shown stays, and is said to be
// old.
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'

export default function StaleNotice({ places }) {
  const { t } = useTranslation('addons')
  if (!places.data || !places.error) return null
  return (
    <Callout tone="warn" role="alert" testId="places-stale"
      actions={<Button size="sm" icon="refresh" busy={places.loading} onClick={() => places.reload()}>{t('places.checkAgain')}</Button>}>
      {t('places.stale', { reason: places.error.message })}
    </Callout>
  )
}
