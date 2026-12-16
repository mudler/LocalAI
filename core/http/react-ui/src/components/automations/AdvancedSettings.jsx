/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { unusableConnections } from '../../utils/triggerDelivery'
import { ActsEditor } from '../TriggerActs'
import DeliveryField from '../agents/DeliveryField'
import { AutomationSend } from '../agents/MaySend'
import { Group } from './WizardBits'

// The settings most automations never change, in groups with plain names:
// how often it may run, what it may do on its own, where the answer goes,
// and which files and Home widget it uses. The wizard and the editor show
// the same groups. answer is false when no agent answers (a reminder or a
// workflow), so "Where the answer goes" is left out.
export default function AdvancedSettings({ d, set, picked, delivery, onDelivery, options, destinations, destError, icons, answer = true, trigger = null, onAgentAllowed }) {
  const { t } = useTranslation(['agents', 'chats'])
  const setTask = (patch) => set({ task: { ...d.task, ...patch } })
  return (
    <div className="au-groups">
      <Group title={t('automations.groups.limits')} hint={t('automations.groups.limitsHint')} testId="au-group-limits">
        <div className="aj-row2">
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="au-cap">{t('automations.groups.cap')}</label>
            <input id="au-cap" className="dk-input" type="number" min={0} max={1000} placeholder="24" value={d.task.dailyCap} onChange={(e) => setTask({ dailyCap: e.target.value })} />
          </div>
          <div className="dk-field aj-time">
            <label className="dk-label" htmlFor="au-limit">{t('automations.groups.runLimit')}</label>
            <input id="au-limit" className="dk-input" value={d.task.runLimit} placeholder={t('jobs.edit.runLimitPlaceholder')} onChange={(e) => setTask({ runLimit: e.target.value })} />
          </div>
          {d.kind !== 'schedule' && (
            <div className="dk-field aj-time">
              <label className="dk-label" htmlFor="au-gap">{t('automations.gap')}</label>
              <input id="au-gap" className="dk-input" type="number" min={0} max={86400} placeholder="60" value={d.gap} onChange={(e) => set({ gap: e.target.value })} />
            </div>
          )}
        </div>
        <p className="dk-hint">{t('automations.groups.limitsMore')}</p>
      </Group>
      <Group title={t('automations.groups.acts')} hint={t('automations.groups.actsHint')} testId="au-group-acts">
        <ActsEditor value={d.task.acts} onChange={(acts) => setTask({ acts })} agentGrants={picked ? picked.builtins || [] : null} writes={d.writes} lock="" />
      </Group>
      {answer && (
        <Group title={t('automations.groups.answer')} hint={t('automations.groups.answerHint')} testId="au-group-answer">
          <DeliveryField value={delivery} onChange={onDelivery} options={options} unusable={unusableConnections(destinations)} trigger={trigger} fromChat={!!trigger?.source_chat_id} error={destError} icons={icons} />
          <AutomationSend acts={d.task.acts} onActs={(acts) => setTask({ acts })} agent={picked || null} onAllowed={onAgentAllowed} readOnly={!!trigger?.read_only} />
        </Group>
      )}
      <Group title={t('automations.groups.files')} hint={t('automations.groups.filesHint')} testId="au-group-files">
        {['reads', 'writes', 'widget'].map((k) => (
          <div className="dk-field" key={k}>
            <label className="dk-label" htmlFor={`au-${k}`}>{t(`automations.plan.${k}`)}</label>
            <input id={`au-${k}`} className="dk-input" value={d[k]} placeholder={t(`automations.groups.${k}Placeholder`)} onChange={(e) => set({ [k]: e.target.value })} />
          </div>
        ))}
      </Group>
    </div>
  )
}
