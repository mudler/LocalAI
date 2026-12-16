/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import Dialog from '../Dialog'
import { Button, Callout } from '../ui'
import { limitReason, planLimit } from '../../utils/installStorage'
import { bytes } from '../../utils/storageReclaim'
import './storage-notices.css'

const SETTINGS = '/app/settings?group=storage'
// The heads-up names this many models and counts the rest.
const NAMED = 3

function SettingsLink() {
  const { t } = useTranslation('models')
  return <Link className="dk-link" to={SETTINGS}>{t('reclaim.openSettings')}</Link>
}

// The category, the space needed and why the limit cannot be met.
function LimitFacts({ limit }) {
  const { t } = useTranslation('models')
  const values = { needed: bytes(limit.needed), limit: bytes(limit.limit), kept: bytes(limit.kept), shortfall: bytes(limit.shortfall) }
  const reason = limitReason(limit)
  // Removing or unpinning models cannot help a download that is too large.
  const tooLarge = reason === 'tooLarge' || reason === 'diskTotal'
  return (
    <>
      <span className="reclaim-facts">
        <span>{t('reclaim.limit.category', { category: t(`reclaim.category.${limit.category}`, { defaultValue: limit.category }) })}</span>
        {limit.needed > 0 && <span>{t('reclaim.limit.needed', values)}</span>}
        {reason && <span data-testid="storage-limit-why">{t(`reclaim.why.${reason}`, values)}</span>}
      </span>
      <span className="reclaim-line">{t(tooLarge ? 'reclaim.limit.hintTooLarge' : 'reclaim.limit.hint')} <SettingsLink /></span>
    </>
  )
}

// An install that a storage limit stopped.
export function StorageLimitFailure({ limit, testId = 'storage-limit-error' }) {
  const { t } = useTranslation('models')
  return (
    <Callout tone="error" role="alert" title={t('reclaim.limit.failed')} testId={testId}>
      <LimitFacts limit={limit} />
    </Callout>
  )
}

function PlanBody({ plan }) {
  const { t, i18n } = useTranslation('models')
  const names = plan.evict.slice(0, NAMED).map(item => item.id)
  const more = plan.evict_total - names.length
  const list = new Intl.ListFormat(i18n.language, { style: 'short', type: 'unit' })
    .format(more > 0 ? [...names, t('reclaim.headsUp.more', { count: more })] : names)
  return (
    <>
      <span className="reclaim-line">{t('reclaim.headsUp.body', { size: bytes(plan.bytes_freed) })}</span>
      <span className="reclaim-line dk-mono reclaim-names">{list}</span>
    </>
  )
}

// The line before an Install button: what the install would delete, or that
// it cannot succeed. `plan` is a dry run that has something to say, or null.
export function InstallHeadsUp({ plan }) {
  const { t } = useTranslation('models')
  if (!plan) return null
  if (!plan.sufficient) {
    return (
      <Callout tone="error" title={t('reclaim.limit.cannot')} testId="install-cannot-fit">
        <LimitFacts limit={planLimit(plan)} />
      </Callout>
    )
  }
  return (
    <Callout tone="warn" title={t('reclaim.headsUp.title', { count: plan.evict_total })} testId="install-heads-up">
      <PlanBody plan={plan} />
      <span className="reclaim-line"><SettingsLink /></span>
    </Callout>
  )
}

// The same, as a question, for an install started where there is no line.
// Cancel holds the focus, so Enter on an opened dialog installs nothing.
export function InstallGuardDialog({ pending, onClose }) {
  const { t } = useTranslation(['models', 'common'])
  if (!pending) return null
  const { plan, proceed } = pending
  const fits = plan.sufficient
  const confirm = () => { onClose(); proceed() }
  return (
    <Dialog
      role="alertdialog"
      labelId="install-guard-title"
      testId="install-guard"
      title={fits ? t('reclaim.headsUp.title', { count: plan.evict_total }) : t('reclaim.limit.cannot')}
      closable={false}
      onClose={onClose}
      foot={(
        <>
          <Button onClick={onClose} data-autofocus>{t('common:actions.cancel')}</Button>
          <Button variant={fits ? 'danger' : 'secondary'} onClick={confirm} data-testid="install-guard-confirm">
            {fits ? t('reclaim.headsUp.confirm') : t('reclaim.limit.tryAnyway')}
          </Button>
        </>
      )}
    >
      <div className="reclaim-dialog">{fits ? <PlanBody plan={plan} /> : <LimitFacts limit={planLimit(plan)} />}</div>
    </Dialog>
  )
}
