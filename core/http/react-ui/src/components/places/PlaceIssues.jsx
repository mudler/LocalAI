/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
// Why a bot shows fewer channels than it could, and what to do.
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import { bindingOf } from './placesModel'

export default function PlaceIssues({ data, busy, onRetry }) {
  const { t } = useTranslation('addons')
  return data.issues.map((i) => {
    const bot = bindingOf(data, i.binding)?.name || ''
    return (
      <Callout key={`${i.binding}:${i.reason}`} tone="warn" testId="place-issue"
        actions={<Button size="sm" icon="refresh" busy={busy} onClick={onRetry}>{t('places.checkAgain')}</Button>}>
        {i.reason === 'missing_scope' ? t('places.issue.scope', { bot, scope: i.scope }) : t('places.issue.partial', { bot })}
      </Callout>
    )
  })
}
