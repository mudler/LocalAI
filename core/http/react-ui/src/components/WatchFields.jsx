/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { Callout } from './ui'
import { OFFSET_CHOICES, offsetWords } from '../utils/watch'

// The reminder rule of a watch and the time zone it uses. With no add-on that
// reports its changes, the rule is replaced by a word on how to get one.
export default function WatchFields({ watch, zone, sources, onChange, onZone }) {
  const { t } = useTranslation('chats')
  const set = (field, value) => onChange({ ...watch, [field]: value })
  const offsetLabel = (m) => offsetWords(t, m)
  const rule = sources && sources.length === 0 ? (
    <Callout tone="info" title={t('watch.emptyTitle')} testId="watch-empty">
      {t('watch.emptyBody')}
    </Callout>
  ) : (
    <div className="aj-form" data-testid="watch-fields">
      <div className="dk-field">
        <label className="dk-label" htmlFor="aj-watch-offset">{t('watch.offset')}</label>
        <span className="dk-select-wrap">
          <select id="aj-watch-offset" className="dk-select" value={watch.offset} onChange={(e) => set('offset', e.target.value)}>
            {OFFSET_CHOICES.map((m) => <option key={m} value={String(m)}>{offsetLabel(m)}</option>)}
            {!OFFSET_CHOICES.map(String).includes(watch.offset) && watch.offset !== 'none' && (
              <option value={watch.offset}>{offsetLabel(Number(watch.offset))}</option>
            )}
            <option value="none">{t('watch.none')}</option>
          </select>
        </span>
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor="aj-watch-allday">{t('watch.allDay')}</label>
        <span className="dk-select-wrap">
          <select id="aj-watch-allday" className="dk-select" value={watch.allDay} onChange={(e) => set('allDay', e.target.value)}>
            <option value="morning">{t('watch.allDayMorning')}</option>
            <option value="none">{t('watch.allDayNone')}</option>
          </select>
        </span>
      </div>
      <fieldset className="dk-field">
        <legend className="dk-label">{t('watch.quiet')}</legend>
        <div className="aj-row">
          <label className="dk-label" htmlFor="aj-watch-qfrom">{t('watch.quietFrom')}</label>
          <input id="aj-watch-qfrom" type="time" className="dk-input" value={watch.quietFrom} onChange={(e) => set('quietFrom', e.target.value)} />
          <label className="dk-label" htmlFor="aj-watch-qto">{t('watch.quietTo')}</label>
          <input id="aj-watch-qto" type="time" className="dk-input" value={watch.quietTo} onChange={(e) => set('quietTo', e.target.value)} />
        </div>
        <p className="dk-hint">{t('watch.quietHelp')} {zone}</p>
      </fieldset>
      <div className="dk-field">
        <label className="dk-label" htmlFor="aj-watch-tasks">{t('watch.tasks')}</label>
        <textarea id="aj-watch-tasks" className="dk-textarea" rows={3} maxLength={1000} value={watch.tasks} onChange={(e) => set('tasks', e.target.value)} aria-describedby="aj-watch-tasks-h" />
        <p className="dk-hint" id="aj-watch-tasks-h">{t('watch.tasksHelp')}</p>
      </div>
    </div>
  )
  return (
    <>
      {rule}
      <div className="dk-field">
        <label className="dk-label" htmlFor="au-zone">{t('triggersPage.zone')}</label>
        <input id="au-zone" className="dk-input" value={zone} onChange={(e) => onZone(e.target.value)} />
      </div>
    </>
  )
}
