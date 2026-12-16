/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import Icon from '../Icon'
import { canAdopt } from '../../utils/modelUpdates'
import './model-updates.css'

// The bulk side of adopting, on the Updates page: "Adopt all" and "Dismiss
// all" for the models that record no gallery origin, the summary of the last
// "Adopt all" (adopted, needs input, failed) with a retry for what is left, and
// the list of the models that were dismissed, with Restore. `model` is the
// useModelUpgradeActions result; `renderRow` draws a model row as the page
// does, so a dismissed row has the same Adopt (retry), picker and Restore as
// any other. Dismissed models are not in `rows`, so no count here or in a
// badge includes them.
export default function ModelAdoptBulk({ model, rows, dismissed, renderRow }) {
  const { t } = useTranslation('updates')
  const [open, setOpen] = useState(false)
  const adoptable = rows.filter(canAdopt)
  const sum = model.summary
  const left = sum ? [...sum.input, ...sum.failed] : []
  const leftRows = rows.filter(r => model.failures[r.name])
  if (adoptable.length === 0 && !sum && dismissed.length === 0) return null
  return (
    <section className="uc-group mu-bulk" aria-label={t('model.bulk.title')} data-testid="updates-adopt-bulk">
      {(adoptable.length > 0 || sum) && (
        <div className="mu-bulk__bar">
          <span className="mu-note">{t('model.bulk.count', { count: adoptable.length })}</span>
          <span className="hstack">
            <Button size="sm" variant="primary" icon="link" busy={model.bulkBusy} disabled={model.bulkBusy || adoptable.length === 0} onClick={() => model.adoptAll(adoptable)} data-testid="updates-adopt-all">
              {t('model.bulk.adoptAll', { count: adoptable.length })}
            </Button>
            <Button size="sm" variant="ghost" icon="eye-off" disabled={model.bulkBusy || adoptable.length === 0} onClick={() => model.dismissAll(adoptable)} data-testid="updates-dismiss-all">
              {t('model.bulk.dismissAll')}
            </Button>
          </span>
        </div>
      )}
      {sum && (
        <Callout tone={sum.failed.length > 0 ? 'warn' : 'info'} testId="model-adopt-summary">
          <p>{t('model.bulk.summary', { adopted: sum.adopted.length, input: sum.input.length, failed: sum.failed.length })}</p>
          {left.length > 0 && (
            <ul className="mu-bulk__list">
              {left.map(r => (
                <li key={r.name} data-testid="model-adopt-left" data-name={r.name} data-kind={r.kind}>
                  {t(r.kind === 'input' ? 'model.bulk.leftInput' : 'model.bulk.leftFailed', { name: r.name, message: r.message || t('row.noReason') })}
                </li>
              ))}
            </ul>
          )}
          <span className="hstack">
            {leftRows.length > 0 && (
              <Button size="sm" icon="refresh" busy={model.bulkBusy} disabled={model.bulkBusy} onClick={() => model.retryLeftovers(leftRows)} data-testid="updates-adopt-retry">
                {t('model.bulk.retry', { count: leftRows.length })}
              </Button>
            )}
            <Button size="sm" variant="ghost" onClick={model.clearSummary} data-testid="model-adopt-summary-close">{t('dialog.close')}</Button>
          </span>
        </Callout>
      )}
      {dismissed.length > 0 && (
        <div className="uc-current__line" data-testid="updates-dismissed">
          <Icon name="eye-off" />
          <strong>{t('model.dismiss.group', { count: dismissed.length })}</strong>
          <Button size="sm" variant="ghost" aria-expanded={open} onClick={() => setOpen(v => !v)} data-testid="updates-dismissed-toggle">
            {open ? t('group.hide') : t('group.show')}
          </Button>
          {open && (
            <Button size="sm" variant="ghost" icon="eye" disabled={model.bulkBusy} onClick={() => model.restoreAll(dismissed)} data-testid="updates-restore-all">
              {t('model.dismiss.restoreAll')}
            </Button>
          )}
        </div>
      )}
      {dismissed.length > 0 && open && <ul className="uc-list" data-testid="updates-dismissed-list">{dismissed.map(renderRow)}</ul>}
    </section>
  )
}
