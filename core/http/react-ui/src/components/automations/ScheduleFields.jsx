/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { EVERY_HOURS, EVERY_MINUTES, HOURLY_MINUTES, dayCodes } from '../../utils/chatTrigger'
import { baseOf, joinFolder, subOf } from '../../utils/triggerProjects'

// The fields of the schedule: the preset chosen, then what that preset needs.
export default function ScheduleFields({ form, setForm, folders, noFiles, allowed, problem, t, presets }) {
  const s = form.schedule
  const set = (patch) => setForm({ ...form, schedule: { ...s, ...patch } })
  const hasTime = ['daily', 'weekdays', 'weekly', 'monthly', 'once'].includes(s.preset)
  const folderList = useId()
  return (
    <>
      <div className="dk-field">
        <label className="dk-label" htmlFor="aj-when">{t('chats:triggersPage.when')}</label>
        <span className="dk-select-wrap">
          <select id="aj-when" className="dk-select" value={s.preset} onChange={(e) => set({ preset: e.target.value })}>
            {presets.map((p) => <option key={p} value={p}>{t(`chats:triggersPage.presets.${p}`)}</option>)}
          </select>
        </span>
      </div>
      <div className="aj-row2">
        {hasTime && (
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-time">{t('chats:triggersPage.time')}</label>
            <input id="aj-time" className="dk-input" type="time" value={s.time} required onChange={(e) => set({ time: e.target.value })} />
          </div>
        )}
        {s.preset === 'monthly' && (
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-day">{t('chats:triggersPage.dayOfMonth')}</label>
            <input id="aj-day" className="dk-input" type="number" min={1} max={31} value={s.day} onChange={(e) => set({ day: Number(e.target.value) })} />
          </div>
        )}
        {s.preset === 'once' && (
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-date">{t('chats:triggersPage.date')}</label>
            <input id="aj-date" className="dk-input" type="date" value={s.date} required onChange={(e) => set({ date: e.target.value })} />
          </div>
        )}
        {s.preset === 'hourly' && (
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-minute">{t('chats:triggersPage.minute')}</label>
            <span className="dk-select-wrap">
              <select id="aj-minute" className="dk-select" value={s.minute} onChange={(e) => set({ minute: Number(e.target.value) })}>
                {HOURLY_MINUTES.map((m) => <option key={m} value={m}>{String(m).padStart(2, '0')}</option>)}
              </select>
            </span>
          </div>
        )}
        {s.preset === 'everyHours' && (
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-hours">{t('chats:triggersPage.everyHours')}</label>
            <span className="dk-select-wrap">
              <select id="aj-hours" className="dk-select" value={s.hours} onChange={(e) => set({ hours: Number(e.target.value) })}>
                {EVERY_HOURS.map((h) => <option key={h} value={h}>{h}</option>)}
              </select>
            </span>
          </div>
        )}
        {s.preset === 'everyMinutes' && (
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-minutes">{t('chats:triggersPage.everyMinutes')}</label>
            <span className="dk-select-wrap">
              <select id="aj-minutes" className="dk-select" value={s.minutes} onChange={(e) => set({ minutes: Number(e.target.value) })}>
                {EVERY_MINUTES.map((m) => <option key={m} value={m}>{m}</option>)}
              </select>
            </span>
          </div>
        )}
        {s.preset === 'cron' && (
          <div className="dk-field">
            <label className="dk-label" htmlFor="aj-cron">{t('chats:triggersPage.cron')}</label>
            <input id="aj-cron" className="dk-input dk-input--mono" value={s.cron} spellCheck={false} onChange={(e) => set({ cron: e.target.value })} />
          </div>
        )}
        {s.preset !== 'file' && (
          <div className="dk-field">
            <label className="dk-label" htmlFor="aj-zone">{t('chats:triggersPage.zone')}</label>
            <input id="aj-zone" className="dk-input" value={form.zone} onChange={(e) => setForm({ ...form, zone: e.target.value })} />
          </div>
        )}
      </div>
      {s.preset === 'weekly' && (
        <fieldset className="dk-field aj-days">
          <legend className="dk-label">{t('chats:triggersPage.days')}</legend>
          <div className="aj-presets">
            {dayCodes.map((d) => (
              <button
                key={d}
                type="button"
                className="dk-chip"
                aria-pressed={s.days.includes(d)}
                onClick={() => set({ days: s.days.includes(d) ? s.days.filter((x) => x !== d) : [...s.days, d] })}
              >
                {t(`chats:triggersPage.day.${d}`)}
              </button>
            ))}
          </div>
        </fieldset>
      )}
      {s.preset === 'file' && noFiles && <p className="dk-hint" role="note" data-testid="aj-folder-nofiles">{t('jobs.edit.watchNoFiles')}</p>}
      {s.preset === 'file' && (
        <div className="aj-row2">
          {allowed ? (
            <FenceFolder form={form} setForm={setForm} allowed={allowed} problem={problem} t={t} />
          ) : (
            <div className="dk-field">
              <label className="dk-label" htmlFor="aj-folder">{t('chats:triggersPage.folder')}</label>
              <input id="aj-folder" className="dk-input" list={folderList} value={form.folder} required placeholder="/Contracts"
                aria-invalid={problem ? true : undefined} aria-describedby={problem ? 'aj-folder-err' : undefined}
                onChange={(e) => setForm({ ...form, folder: e.target.value })} />
              <datalist id={folderList}>{folders.map((f) => <option key={f} value={f} />)}</datalist>
              {problem && <p className="dk-field-error" id="aj-folder-err" role="alert" data-testid="aj-folder-problem">{t(`jobs.edit.folder.${problem}`)}</p>}
            </div>
          )}
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="aj-quiet">{t('chats:triggersPage.quiet')}</label>
            <input id="aj-quiet" className="dk-input" type="number" min={0} max={86400} value={form.quiet} placeholder="30"
              onChange={(e) => setForm({ ...form, quiet: e.target.value })} />
          </div>
        </div>
      )}
    </>
  )
}

// The folder of a file trigger of an agent that works inside a fence: one of the
// agent's own folders, and an optional subfolder inside it. The server refuses
// any other folder, so none is offered; a stored folder that is now outside
// shows as a problem and asks for a new choice.
function FenceFolder({ form, setForm, allowed, problem, t }) {
  const base = baseOf(form.folder, allowed)
  const sub = base ? subOf(form.folder, base) : ''
  const pick = (nextBase, nextSub) => setForm({ ...form, folder: nextBase ? joinFolder(nextBase, nextSub) : '' })
  if (allowed.length === 0) {
    return <p className="dk-field-error" role="alert" data-testid="aj-folder-problem">{t('jobs.edit.folder.noFolders')}</p>
  }
  return (
    <div className="dk-field aj-fence">
      <label className="dk-label" htmlFor="aj-folder">{t('chats:triggersPage.folder')}</label>
      <div className="aj-fence__row">
        <span className="dk-select-wrap aj-fence__base">
          <select id="aj-folder" className="dk-select" value={base} data-testid="aj-folder-base"
            aria-invalid={problem ? true : undefined} aria-describedby={problem ? 'aj-folder-err' : 'aj-folder-hint'}
            onChange={(e) => pick(e.target.value, sub)}>
            {!base && <option value="">{t('jobs.edit.folder.choose')}</option>}
            {allowed.map((f) => <option key={f} value={f}>{f}</option>)}
          </select>
        </span>
        <input className="dk-input aj-fence__sub" value={sub} placeholder={t('jobs.edit.folder.subPlaceholder')} disabled={!base}
          aria-label={t('jobs.edit.folder.sub')} data-testid="aj-folder-sub" spellCheck={false}
          onChange={(e) => pick(base, e.target.value)} />
      </div>
      {problem
        ? <p className="dk-field-error" id="aj-folder-err" role="alert" data-testid="aj-folder-problem">{t(`jobs.edit.folder.${problem}`, { folders: allowed.join(', ') })}</p>
        : <p className="dk-hint" id="aj-folder-hint">{t('jobs.edit.folder.hint')}</p>}
    </div>
  )
}
