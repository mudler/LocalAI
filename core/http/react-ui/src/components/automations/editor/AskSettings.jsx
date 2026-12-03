/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { ASK_WAITS, approvalOf, newAsk, outsideUnasked } from '../../../utils/automationGraph'
import { Callout } from '../../ui'
import Icon from '../../Icon'

// The name of the "If rejected" output of a step that asks.
const REJECTED = 'rejected'

// "Before it runs": whether the step asks a person first, and how.
// Approvals are opt-in and off by default: the step runs unattended unless
// the person turns its approval on. The server says which steps can send or
// delete (ctx.approvals); such a step that also reads what other people
// write gets a warning that does not block anything. The person chooses
// who is asked, how long the run waits, what happens without an answer, the
// message, whether they may edit before approving and, for a step that asks
// before it starts, where a rejection goes. An agent step asks at each call
// that sends or deletes, so a rejection ends it: it has no "If rejected".
export default function AskSettings({ step, ctx, update }) {
  const { t } = useTranslation('agents')
  const ap = approvalOf(step, ctx.approvals)
  if (!ap.show) return null
  const ask = step.ask
  const agent = step.kind === 'agent'
  const set = (patch) => update({ ask: { ...ask, ...patch } })
  const id = (name) => `au-ask-${name}-${step.id}`
  const project = !!ctx.projectId
  const who = ask?.who?.includes('project') ? 'project' : 'owner'
  return (
    <section className="au-insp-sec" data-testid="au-before">
      <h3>{t('automations.step.before')}</h3>
      {ap.skipped && (
        <p className="au-approval" data-testid="au-ask-skipped">
          <Icon name="shield" /> {t('automations.ask.skipped')}
        </p>
      )}
      {ap.risky && <p className="dk-hint">{t(agent ? 'automations.ask.agentCan' : 'automations.ask.stepCan')}</p>}
      <label className="aj-check">
        <input type="checkbox" className="dk-check" checked={!!ask} data-testid="au-ask-on"
          onChange={(e) => update({ ask: e.target.checked ? newAsk() : undefined })} />
        {t('automations.ask.on')}
      </label>
      {!ask && <p className="dk-hint" data-testid="au-ask-off">{t('automations.ask.off')}</p>}
      {outsideUnasked(step, ctx.approvals, ctx.outsideAny?.(step)) && (
        <Callout tone="warn" title={t('automations.ask.outsideTitle')} testId="au-ask-outside">{t('automations.ask.outside')}</Callout>
      )}
      {ask && (
        <div className="aj-form">
          <div className="dk-field">
            <label className="dk-label" htmlFor={id('who')}>{t('automations.ask.who')}</label>
            <span className="dk-select-wrap">
              <select id={id('who')} className="dk-select" value={who} data-testid="au-ask-who"
                onChange={(e) => set({ who: [e.target.value] })}>
                <option value="owner">{t('automations.ask.whoOwner')}</option>
                <option value="project" disabled={!project && who !== 'project'}>{t('automations.ask.whoProject')}</option>
              </select>
            </span>
            <p className="dk-hint">{t(who === 'project' ? 'automations.ask.whoProjectHint' : project ? 'automations.ask.whoOwnerHint' : 'automations.ask.noProject')}</p>
          </div>
          <div className="aj-row2">
            <div className="dk-field">
              <label className="dk-label" htmlFor={id('wait')}>{t('automations.ask.wait')}</label>
              <span className="dk-select-wrap">
                <select id={id('wait')} className="dk-select" value={ask.wait_seconds || 86400} data-testid="au-ask-wait"
                  onChange={(e) => set({ wait_seconds: Number(e.target.value) })}>
                  {[...new Set([...ASK_WAITS, ask.wait_seconds || 86400])].sort((a, b) => a - b).map((s) => (
                    <option key={s} value={s}>{t(`automations.ask.wait${s}`, { defaultValue: t('automations.duration.hours', { count: Math.round(s / 3600) }) })}</option>
                  ))}
                </select>
              </span>
            </div>
            <div className="dk-field">
              <label className="dk-label" htmlFor={id('late')}>{t('automations.ask.late')}</label>
              <span className="dk-select-wrap">
                <select id={id('late')} className="dk-select" value={ask.if_no_answer || 'skip'} data-testid="au-ask-late"
                  onChange={(e) => set({ if_no_answer: e.target.value })}>
                  <option value="skip">{t('automations.ask.lateSkip')}</option>
                  <option value="stop">{t('automations.ask.lateStop')}</option>
                </select>
              </span>
            </div>
          </div>
          <div className="dk-field">
            <label className="dk-label" htmlFor={id('msg')}>{t('automations.ask.message')}</label>
            <textarea id={id('msg')} className="dk-textarea" rows={2} maxLength={2000} value={ask.message || ''} data-testid="au-ask-message"
              placeholder={t('automations.ask.messageHint')} onChange={(e) => set({ message: e.target.value })} />
          </div>
          <label className="aj-check">
            <input type="checkbox" className="dk-check" checked={!!ask.can_edit} data-testid="au-ask-edit"
              onChange={(e) => set({ can_edit: e.target.checked })} />
            {t('automations.ask.canEdit')}
          </label>
          {!agent && (
            <label className="aj-check">
              <input type="checkbox" className="dk-check" checked={!!ask.on_reject_output} data-testid="au-ask-reject"
                onChange={(e) => set({ on_reject_output: e.target.checked ? REJECTED : undefined })} />
              {t('automations.ask.onReject')}
            </label>
          )}
          <p className="dk-hint">{t(agent ? 'automations.ask.agentWaits' : 'automations.ask.waits')}</p>
        </div>
      )}
    </section>
  )
}
