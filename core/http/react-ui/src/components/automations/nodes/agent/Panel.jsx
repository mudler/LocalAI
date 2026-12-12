/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { CAP_CHAT } from '../../../../utils/capabilities'
import { unusableConnections } from '../../../../utils/triggerDelivery'
import ModelPicker from '../../../ModelPicker'
import DeliveryField from '../../../agents/DeliveryField'
import { AutomationSend } from '../../../agents/MaySend'
import { Callout } from '../../../ui'
import { addonAct, agentOf } from './model'

// An agent step: which agent, what more to tell it, and whether it may send
// messages itself. A one-step automation may also run with no agent: a model
// answers the prompt, and the answer goes where the trigger reports.
export default function AgentPanel({ step, update, ctx }) {
  const { t } = useTranslation(['agents', 'chats'])
  const c = step.config || {}
  const set = (patch) => update({ config: { ...c, ...patch } })
  const agent = agentOf(step, ctx)
  const channels = (ctx.deliveryOptions || []).filter((o) => o.kind === 'channel')
  const acts = ctx.acts || []
  const titleOf = (id) => (ctx.catalog.actions || []).find((a) => a.addon === id && a.addon_title)?.addon_title || id
  const grant = (id, on) => ctx.setActs?.(on ? [...new Set([...acts, addonAct(id)])].sort() : acts.filter((a) => a !== addonAct(id)))
  return (
    <div className="aj-form">
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-agent-${step.id}`}>{t('automations.agent.which')}</label>
        <span className="dk-select-wrap">
          <select id={`au-agent-${step.id}`} className="dk-select" value={c.agent || ''} data-testid="au-agent-pick" onChange={(e) => set({ agent: e.target.value })}>
            <option value="" disabled={!ctx.simple}>{t(ctx.simple ? 'jobs.edit.noAgent' : 'automations.agent.pick')}</option>
            {(ctx.catalog.agents || []).map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
          </select>
        </span>
        {agent?.description && <p className="dk-hint">{agent.description}</p>}
      </div>
      {ctx.simple && !c.agent && (
        <div className="dk-field">
          <span className="dk-label">{t('jobs.edit.model')}</span>
          <ModelPicker variant="field" searchable value={c.model || ''} onChange={(model) => set({ model })} capability={CAP_CHAT} />
        </div>
      )}
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-instr-${step.id}`}>{t(ctx.simple ? 'automations.prompt' : 'automations.agent.instructions')}</label>
        <textarea id={`au-instr-${step.id}`} className="dk-textarea" rows={4} value={c.instructions || ''} data-testid="au-instructions"
          onChange={(e) => set({ instructions: e.target.value })} />
        <p className="dk-hint">{t(ctx.simple ? 'automations.agent.promptHint' : 'automations.agent.placeholderHint')}</p>
      </div>
      {ctx.simple ? (
        <div className="dk-field">
          <span className="dk-label">{t('automations.groups.answer')}</span>
          <DeliveryField value={ctx.delivery} onChange={ctx.setDelivery} options={ctx.deliveryOptions} unusable={unusableConnections(ctx.destinations)}
            trigger={ctx.trigger} fromChat={!!ctx.trigger?.source_chat_id} error={ctx.destError} icons={ctx.icons} />
          {ctx.trigger && (
            <AutomationSend acts={ctx.d.task.acts} onActs={(a) => ctx.set({ task: { ...ctx.d.task, acts: a } })} agent={ctx.picked || null} onAllowed={ctx.reloadAgents} readOnly={!!ctx.trigger.read_only} />
          )}
        </div>
      ) : (
        <div className="dk-field" data-testid="au-agent-send">
          <label className="aj-check">
            <input type="checkbox" className="dk-check" checked={!!c.send} onChange={(e) => set({ send: e.target.checked })} />
            {t('automations.agent.send')}
          </label>
          <p className="dk-hint">
            {channels.length
              ? t('automations.agent.sendTo', { channels: channels.map((o) => o.label).join(', ') })
              : t('automations.agent.sendNone')}
          </p>
          {c.send && ctx.outside(step) && (
            <Callout tone="warn" title={t('automations.agent.outsideTitle')} testId="au-outside-warning">{t('automations.agent.outside')}</Callout>
          )}
        </div>
      )}
      {!ctx.simple && (agent?.addons || []).length > 0 && (
        <div className="dk-field" data-testid="au-agent-addons">
          <span className="dk-label">{t('automations.agent.addonsTitle')}</span>
          {agent.addons.map((id) => (
            <label key={id} className="aj-check">
              <input type="checkbox" className="dk-check" checked={acts.includes(addonAct(id))} data-testid={`au-agent-addon-${id}`}
                onChange={(e) => grant(id, e.target.checked)} />
              {t('automations.agent.addonAct', { addon: titleOf(id) })}
            </label>
          ))}
          <p className="dk-hint">{t('automations.agent.addonsHint')}</p>
        </div>
      )}
    </div>
  )
}
