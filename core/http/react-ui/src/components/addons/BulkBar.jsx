/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import { bulkSummary } from './addonTableModel'

// The bar over the table while rows are selected. It offers only what fits
// the selection: Update for the add-ons that have an update, Turn on for the
// ones that are off, Turn off for the ones that run, Remove for the ones that
// may be removed. Each button says how many it applies to. While a run goes,
// the buttons wait; after it, the summary stays with the failures on their
// rows until it is closed.
export default function BulkBar({ count, targets, run, onAct, onClear, onCloseRun }) {
  const { t } = useTranslation('addons')
  const running = Boolean(run && run.running)
  const sum = run ? bulkSummary(run.status) : null
  const act = (kind, key, variant = 'secondary', icon) => targets[kind].length > 0 && (
    <Button size="sm" variant={variant} icon={icon} disabled={running} onClick={() => onAct(kind)} data-testid={`bulk-${kind}`}>
      {t(key, { count: targets[kind].length })}
    </Button>
  )
  return (
    <div className="ao-bulk" role="region" aria-label={t('bulk.label')} data-testid="bulk-bar">
      {count > 0 && <div className="ao-bulk__bar">
        <span className="ao-bulk__count" data-testid="bulk-count">{t('bulk.selected', { count })}</span>
        <div className="ao-bulk__acts">
          {act('update', 'bulk.update', 'secondary', 'arrow-up')}
          {act('on', 'bulk.turnOn', 'secondary', 'toggle-on')}
          {act('off', 'bulk.turnOff', 'secondary', 'toggle-off')}
          {act('remove', 'bulk.remove', 'danger-ghost', 'trash')}
        </div>
        <Button size="sm" variant="ghost" disabled={running} onClick={onClear} data-testid="bulk-clear">{t('bulk.clear')}</Button>
      </div>}
      {run && (
        <div className="ao-bulk__run" role="status" aria-live="polite" data-testid="bulk-run" data-running={running ? 'true' : 'false'}>
          <span>
            {running
              ? t('bulk.progress', { done: sum.done + sum.failed, total: sum.total })
              : sum.failed > 0 ? t('bulk.endedFailed', { done: sum.done, failed: sum.failed }) : t('bulk.ended', { count: sum.done })}
          </span>
          {!running && <Button size="sm" variant="ghost" onClick={onCloseRun} data-testid="bulk-close">{t('bulk.close')}</Button>}
        </div>
      )}
    </div>
  )
}
