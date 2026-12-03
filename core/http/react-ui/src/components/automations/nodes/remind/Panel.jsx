/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import WatchFields from '../../../WatchFields'

// The reminders of a watch: when they come, the quiet hours, and the note
// they carry. They belong to the trigger, so they save with the start.
export default function RemindPanel({ ctx }) {
  const { t } = useTranslation(['agents', 'chats'])
  const d = ctx.d
  return (
    <div className="aj-form">
      <WatchFields watch={{ ...d.watch, source: d.start.addon }} zone={d.task.zone} sources={ctx.sources} onChange={(watch) => ctx.set({ watch })}
        onZone={(zone) => ctx.set({ task: { ...d.task, zone } })} />
      <div className="dk-field">
        <label className="dk-label" htmlFor="au-note">{t('automations.note')}</label>
        <textarea id="au-note" className="dk-textarea" rows={3} value={d.prompt} onChange={(e) => ctx.set({ prompt: e.target.value })} />
      </div>
    </div>
  )
}
