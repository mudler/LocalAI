/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { chatTriggersApi } from '../../utils/api'
import { joinTimes, presetOrder, scheduleText } from '../../utils/chatTrigger'
import { CALLERS, MIN_SECRET } from '../../utils/automationForm'
import { addonsOf, setupEvent } from '../../utils/automationDraft'
import EventHook from '../chat/EventHook'
import EventTypeFields from './EventTypeFields'
import { Callout } from '../ui'
import OnlyWhen from './OnlyWhen'
import ScheduleFields from './ScheduleFields'
import SenderFields from './SenderFields'
import SetupFields from './SetupFields'
import WebhookData from './WebhookData'
import { CallerSetup, Reach } from './WebhookHelp'
import { Choices, Section } from './WizardBits'

const START_KINDS = [['changes', 'refresh'], ['webhook', 'bolt'], ['schedule', 'clock'], ['file', 'file']]
const SCHEDULE_PRESETS = presetOrder.filter((p) => p !== 'file' && p !== 'event')

// The start of an automation, in three numbered parts: when it happens, the
// data it receives, and only when. The wizard and the Start step of the
// editor show the same parts. chooseKind is false in the editor: a saved
// automation keeps its kind of start. trigger is the saved trigger, so a
// webhook shows its address instead of "after you save".
export default function StartFields({ d, set, starts, sources, folders, allowed, folderIssue, fields, chooseKind = true, trigger = null, compact = false, noFiles = false, describe }) {
  const { t } = useTranslation(['agents', 'chats'])
  const [next, setNext] = useState({ text: '', error: '' })
  const [secret, setSecret] = useState('')
  const setTask = (task) => set({ task })
  const addons = addonsOf(starts)
  const addon = addons.find((a) => a.id === d.start.addon)
  const event = setupEvent(d, starts)
  const filtered = d.kind === 'webhook' || d.kind === 'changes'
  const secretBad = d.kind === 'webhook' && d.hook.mode === 'own' && d.hook.secret.length < MIN_SECRET

  const scheduleLine = d.kind === 'schedule' ? scheduleText(d.task.schedule) : ''
  useEffect(() => {
    if (!scheduleLine) { setNext({ text: '', error: '' }); return undefined }
    let live = true
    const timer = setTimeout(() => {
      chatTriggersApi.preview(scheduleLine, d.task.zone)
        .then((r) => { if (live) setNext({ text: `${r.summary}. ${t('chats:triggersPage.nextRuns', { times: joinTimes(r.times || [], d.task.zone) })}`, error: '' }) })
        .catch((e) => { if (live) setNext({ text: '', error: e?.message || '' }) })
    }, 300)
    return () => { live = false; clearTimeout(timer) }
  }, [scheduleLine, d.task.zone, t])

  return (
    <>
      <Section n={1} title={t('automations.step.when')} testId="au-when">
        {chooseKind && (
          <Choices name={t('automations.step.when')} value={d.kind} compact={compact} onChange={(kind) => set({ kind, conditions: [] })}
            options={START_KINDS.map(([id, icon]) => ({ id, icon, title: t(`automations.kind.${id}.title`), text: t(`automations.kind.${id}.text`) }))} />
        )}
        {d.kind === 'changes' && starts && addons.length === 0 && <Callout tone="info" title={t('chats:watch.emptyTitle')} testId="watch-empty">{t('chats:watch.emptyBody')}</Callout>}
        {d.kind === 'changes' && addons.length > 0 && (
          <div className="aj-form">
            <div className="dk-field">
              <label className="dk-label" htmlFor="au-source">{t('automations.what')}</label>
              <span className="dk-select-wrap">
                <select id="au-source" className="dk-select" value={d.start.addon} disabled={!chooseKind && d.does === 'remind'}
                  onChange={(e) => set({ start: { addon: e.target.value, types: [], setup: {} }, conditions: [] })}>
                  <option value="">{t('chats:watch.sourcePick')}</option>
                  {addons.map((a) => <option key={a.id} value={a.id}>{a.title}</option>)}
                </select>
              </span>
            </div>
            {addon && (
              <EventTypeFields events={addon.events} types={d.start.types} single={d.does !== 'remind'}
                onChange={(types) => set({ start: { ...d.start, types } })} />
            )}
            {d.does !== 'remind' && <SetupFields event={event} values={d.start.setup} describe={describe} onChange={(setup) => set({ start: { ...d.start, setup } })} />}
          </div>
        )}
        {d.kind === 'webhook' && trigger && (
          <div className="aj-form">
            <EventHook trigger={trigger} secret={secret} onSecret={setSecret} />
            <Reach />
            <SenderFields hook={d.hook} onChange={(hook) => set({ hook })} />
          </div>
        )}
        {d.kind === 'webhook' && !trigger && (
          <div className="aj-form">
            <span className="dk-label">{t('automations.caller.label')}</span>
            <Choices name={t('automations.caller.label')} value={d.hook.who} compact={compact} onChange={(who) => set({ hook: { ...d.hook, who } })}
              options={CALLERS.map((id) => ({ id, title: t(`automations.caller.${id}.title`), text: t(`automations.caller.${id}.text`) }))} />
            <fieldset className="dk-field">
              <legend className="dk-label">{t('automations.secret.label')}</legend>
              {['generate', 'own'].map((mode) => (
                <label key={mode} className="aj-check">
                  <input type="radio" name="au-secret" checked={d.hook.mode === mode} onChange={() => set({ hook: { ...d.hook, mode } })} />
                  {t(`automations.secret.${mode}`)}
                </label>
              ))}
              {d.hook.mode === 'own' ? (
                <>
                  <input type="password" className="dk-input dk-input--mono" value={d.hook.secret} maxLength={255} autoComplete="new-password"
                    aria-label={t('automations.secret.own')} data-testid="au-own-secret" onChange={(e) => set({ hook: { ...d.hook, secret: e.target.value } })} />
                  <p className={secretBad && d.hook.secret ? 'dk-field-error' : 'dk-hint'}>{t('automations.secret.min', { count: MIN_SECRET })}</p>
                </>
              ) : <p className="dk-hint">{t('automations.secret.once')}</p>}
            </fieldset>
            <SenderFields hook={d.hook} onChange={(hook) => set({ hook })} />
            <p className="dk-hint">{t('automations.addressLater')}</p>
            <Reach />
            <span className="dk-label">{t('automations.setup.title')}</span>
            <CallerSetup who={d.hook.who} url="" secret="" sample={d.data.sample} />
          </div>
        )}
        {d.kind === 'schedule' && (
          <div className="aj-form">
            <ScheduleFields form={d.task} setForm={setTask} folders={folders} allowed={allowed} problem="" t={t} presets={SCHEDULE_PRESETS} />
            {next.text && <p className="aj-words" data-testid="au-next">{next.text}</p>}
            {next.error && <p className="dk-field-error" role="alert">{next.error}</p>}
          </div>
        )}
        {d.kind === 'file' && (
          <div className="aj-form">
            <ScheduleFields form={{ ...d.task, schedule: { ...d.task.schedule, preset: 'file' } }} setForm={(f) => setTask({ ...f, schedule: d.task.schedule })}
              folders={folders} noFiles={noFiles} allowed={allowed} problem={folderIssue === 'empty' ? '' : folderIssue} t={t} presets={['file']} />
          </div>
        )}
      </Section>

      <Section n={2} title={t('automations.step.data')} testId="au-data">
        {d.kind === 'webhook' ? <WebhookData data={d.data} onChange={(data) => set({ data })} /> : fields.length === 0 ? (
          <p className="dk-hint">{t('automations.data.pickFirst')}</p>
        ) : (
          <ul className="au-data-list">
            {fields.map((f) => (
              <li key={f.path}><code>{f.path}</code><span>{[t(`automations.types.${f.type}`), f.label, f.example && t('automations.data.example', { value: f.example.slice(0, 60) })].filter(Boolean).join(' · ')}</span></li>
            ))}
          </ul>
        )}
      </Section>

      <Section n={3} title={t('automations.step.only')} testId="au-only">
        {filtered
          ? <OnlyWhen conditions={d.conditions} fields={fields} onChange={(conditions) => set({ conditions })} />
          : <p className="dk-hint">{t('automations.only.none')}</p>}
      </Section>
    </>
  )
}
