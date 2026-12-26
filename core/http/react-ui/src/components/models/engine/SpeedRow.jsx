import { useTranslation } from 'react-i18next'
import { CUSTOM_PROFILE } from '../../../utils/engineSettings'
import { rowLevel, rowLine } from '../../../utils/speedRows'
// eslint-disable-next-line no-unused-vars
import ProfileChoice from './ProfileChoice'
import { useProfileSet } from './useProfileSet'

// The speed rows change no memory figure, so their choices have no estimate.
const NO_ESTIMATES = { answers: {}, status: 'idle' }

/**
 * One speed row of the quick setup: Off, Automatic and, when the row has
 * steps that change the output slightly, Maximum. Steps set one by one read
 * as Custom, which changes nothing until a level is picked. The line under
 * the choice says what the level does on this hardware: from the loaded
 * model's report, or from the schema before one is loaded. Maximum turns its
 * steps on only on the devices where they were measured, so with a report it
 * says how many of them apply here.
 *
 *   schema    the normalized schema
 *   row       one of schema.speedRows
 *   values    the editor's flat values
 *   report    what the loaded model reported (utils/engineDefaults), or null
 *   onPick    (profile) => void; applies the level like a profile
 *   readOnly  draw the choice without any way to change it
 *   nested    draw the row as a part of the row above it
 *   children  more under the choice (the drafting choice of the replies row)
 */
export default function SpeedRow({ schema, row, values, report, onPick, readOnly = false, nested = false, children = null }) {
  const { t } = useTranslation('modelEditor')
  const word = (level) => t(`engineSettings.speed.levels.${level}`)
  const profiles = row.profiles.map(p => ({ ...p, name: word(p.level) }))
  const state = useProfileSet({
    t, set: row.set, schema, values, profiles, estimates: NO_ESTIMATES, hasEstimate: false,
    onPick: (p) => onPick({ ...p, speed: { row: row.id, level: p.level } }), readOnly, noMemory: true,
  })
  const level = rowLevel(schema, values, row)
  const shown = state.current === CUSTOM_PROFILE ? CUSTOM_PROFILE : level
  const { key, params } = rowLine(schema, values, row, shown, report)
  // The measured line: alone before a model is loaded, after the count of the
  // steps on for this device once its report knows the row.
  const quality = key === 'max' || (key === 'maxApplies' && params.count > 0)
    ? t(`engineSettings.speed.quality.${row.id}`, { defaultValue: row.quality })
    : ''
  const line = key === 'max'
    ? quality
    : [t(`engineSettings.speed.line.${key}`, { ...params, level: word(key === 'maxApplies' ? 'max' : 'auto') }), quality].filter(Boolean).join(' ')

  return (
    <div className={nested ? 'rt-speed rt-speed--nested' : 'rt-speed'} data-testid={`rt-speed-${row.id}`}>
      <ProfileChoice
        t={t}
        testId={`rt-speed-${row.id}`}
        title={t(`engineSettings.speed.rows.${row.id}`)}
        state={state}
        line={line}
      />
      {children}
    </div>
  )
}
