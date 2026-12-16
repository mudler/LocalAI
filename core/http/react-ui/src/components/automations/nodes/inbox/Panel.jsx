import { useTranslation } from 'react-i18next'

// A Send to Inbox step: a title and a message, each with {name} fields.
export default function InboxPanel({ step, update }) {
  const { t } = useTranslation('agents')
  const c = step.config || {}
  const set = (patch) => update({ config: { ...c, ...patch } })
  return (
    <div className="aj-form">
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-ititle-${step.id}`}>{t('automations.inbox.title')}</label>
        <input id={`au-ititle-${step.id}`} className="dk-input" value={c.title || ''} maxLength={200} data-testid="au-inbox-title"
          placeholder={t('automations.inbox.titlePlaceholder')} onChange={(e) => set({ title: e.target.value })} />
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-imsg-${step.id}`}>{t('automations.inbox.message')}</label>
        <textarea id={`au-imsg-${step.id}`} className="dk-textarea" rows={3} value={c.message || ''} onChange={(e) => set({ message: e.target.value })} />
        <p className="dk-hint">{t('automations.agent.placeholderHint')}</p>
      </div>
    </div>
  )
}
