import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CUSTOM_PROFILE } from '../../../utils/engineSettings'
import { switchReport } from '../../../utils/engineDefaults'
import { advancedGroups, rowLevel } from '../../../utils/speedRows'
import { hasGpuDevice } from '../../../utils/engineDefaults'
import Icon from '../../Icon'
// eslint-disable-next-line no-unused-vars
import EngineField from './EngineField'

/**
 * The fold at the end of the quick setup that holds every speed switch one by
 * one, grouped by the row it belongs to. Each switch says whether it keeps
 * the output exact or changes it, with the measured line. The fold opens by
 * itself when a switch is set by hand, so a model that was tuned one switch
 * at a time shows what it holds.
 *
 *   report  what the loaded model said about each switch, or null
 */
export default function AdvancedSwitches({ schema, values, report, onWrite, onValidity, readOnly }) {
  const { t } = useTranslation('modelEditor')
  const groups = advancedGroups(schema)
  const gpu = report ? hasGpuDevice(report) : true
  const total = groups.reduce((n, g) => n + g.items.length, 0)
  const [open, setOpen] = useState(() => schema.speedRows.some(r => rowLevel(schema, values, r) === CUSTOM_PROFILE))
  const pinned = groups.some(g => g.items.some(i => switchReport(report, i.option)?.kind === 'environment'))

  return (
    <details
      className="rt-switches rt-quick__advanced" data-testid="rt-switches"
      open={open || pinned} onToggle={e => setOpen(e.currentTarget.open)}
    >
      <summary className="rt-quick__summary" data-testid="rt-switches-toggle">
        <Icon name="chevron-right" className="rt-group__chevron" />
        <span>{t('engineSettings.speed.advanced', { count: total })}</span>
      </summary>
      <p className="dk-hint rt-quick__advanced-lead">{t('engineSettings.speed.advancedLead')}</p>
      {groups.map(g => (
        <section className="rt-switches__group" key={g.row || 'other'} data-testid={`rt-switches-${g.row || 'other'}`} aria-labelledby={`rt-switches-${g.row || 'other'}-title`}>
          <h4 className="rt-switches__title" id={`rt-switches-${g.row || 'other'}-title`}>
            {g.row ? t(`engineSettings.speed.rows.${g.row}`) : t('engineSettings.speed.otherHardware')}
          </h4>
          <div className="rt-group__grid">
            {g.items.map(item => (
              <EngineField
                key={item.id}
                item={item}
                values={values}
                onWrite={onWrite}
                onValidity={onValidity}
                readOnly={readOnly}
                patch={{ report: switchReport(report, item.option), gpu }}
              />
            ))}
          </div>
        </section>
      ))}
    </details>
  )
}
