/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, StatusChip, Switch } from '../ui'
import { canAdopt, canHold, canUpgrade } from '../../utils/modelUpdates'
import ModelAdoptPicker from './ModelAdoptPicker'
import { modelChip, useModelDetail } from './modelWords'
import './model-updates.css'

// The update state of one installed gallery model in the Models inspector:
// the chip and the words of the Changes page, the next step (Upgrade or Retry,
// which open the same confirmation), and the "Hold this version" switch. The
// switch applies at once: a held model is upgraded only from here or its row,
// and that ends the hold. "Pin" is a different thing here (it keeps a model in memory).
//
// `model` is a useModelUpgradeActions result; its dialogs are drawn by the
// page (ModelActionDialogs).
export default function ModelUpdateCard({ row, model }) {
  const { t } = useTranslation('updates')
  const detail = useModelDetail(row)
  const holdId = useId()
  if (!row) return null
  const chip = modelChip(row, t)
  const pending = model.actions.pending(row)
  const holdable = canHold(row)
  const failure = model.actions.failure ? model.actions.failure(row) : null
  return (
    <section className="mu-model" aria-labelledby={`${holdId}-title`} data-testid="model-update-card" data-state={row.state}>
      <div className="mu-model__head">
        <span className="detail-pane__label" id={`${holdId}-title`}>{t('model.card.title')}</span>
        {row.dismissed ? <StatusChip tone="idle" icon="eye-off" label={t('model.dismiss.chip')} testId="model-update-chip" /> : chip ? <StatusChip {...chip} testId="model-update-chip" /> : <StatusChip tone="ok" label={t('model.card.current')} testId="model-update-chip" />}
      </div>
      {detail && <p className="mu-model__line">{detail.text}</p>}
      {(canUpgrade(row) || row.state === 'failed' || row.state === 'cleanup') && (
        <div className="hstack">
          {canUpgrade(row) && (
            <Button size="sm" icon="arrow-up" disabled={pending} onClick={() => model.actions.upgrade(row)} data-testid="model-card-upgrade">{t('model.action.upgrade')}</Button>
          )}
          {row.state === 'failed' && (
            <Button size="sm" icon="refresh" busy={pending} disabled={pending} onClick={() => model.actions.retry(row)} data-testid="model-card-retry">{t('row.retry')}</Button>
          )}
          {(row.state === 'cleanup' || (row.removableOld && row.state !== 'updating')) && (
            <Button size="sm" variant="ghost" icon="trash" disabled={pending} onClick={() => model.actions.removeOld(row)} data-testid="model-card-remove-old">{t('model.action.removeOld')}</Button>
          )}
          <Button size="sm" variant="ghost" to="/app/changes">{t('model.card.open')}</Button>
        </div>
      )}
      {canAdopt(row) && failure && (
        <p className="mu-model__line" role="status" data-testid="model-card-adopt-failure">
          {t(failure.kind === 'input' ? 'model.adopt.needsInput' : 'model.adopt.rowFailed', { message: failure.message || t('row.noReason') })}
        </p>
      )}
      {canAdopt(row) && (
        <div className="hstack">
          <Button size="sm" icon={failure ? 'refresh' : 'link'} busy={pending} disabled={pending} onClick={() => model.actions.adopt(row)} aria-label={t(failure ? 'model.action.retryAdoptNamed' : 'model.action.adoptNamed', { name: row.name })} data-testid="model-card-adopt">{t(failure ? 'model.action.retryAdopt' : 'model.action.adopt')}</Button>
          <Button size="sm" variant="ghost" icon="search" disabled={pending} onClick={() => model.actions.choose(row)} data-testid="model-card-choose">{t('model.action.choose')}</Button>
          {row.dismissed
            ? <Button size="sm" variant="ghost" icon="eye" disabled={pending} onClick={() => model.actions.restore(row)} data-testid="model-card-restore">{t('model.dismiss.restore')}</Button>
            : <Button size="sm" variant="ghost" icon="eye-off" disabled={pending} onClick={() => model.actions.dismiss(row)} data-testid="model-card-dismiss">{t('model.dismiss.action')}</Button>}
        </div>
      )}
      {canAdopt(row) && model.actions.pickerOpen(row) && (
        <ModelAdoptPicker
          key={row.id}
          row={row}
          candidates={(failure && failure.candidates) || []}
          confirm={(pick) => model.actions.confirmAdopt(row, pick)}
          onClose={model.actions.closePicker}
        />
      )}
      {holdable && (
        <div className="mu-model__hold">
          <span className="mu-model__hold-text">
            <span id={`${holdId}-hold`}>{t('model.action.hold')}</span>
            <span className="mu-model__hint" id={`${holdId}-hint`}>{t('model.card.holdHint')}</span>
          </span>
          <Switch
            checked={row.held}
            disabled={pending}
            labelledBy={`${holdId}-hold`}
            describedBy={`${holdId}-hint`}
            onChange={(on) => model.actions.setHold(row, on)}
            testId="model-hold-switch"
          />
        </div>
      )}
    </section>
  )
}
