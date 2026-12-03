import { useTranslation } from 'react-i18next'

// The sender name and the event type of a webhook, behind a disclosure.
export default function SenderFields({ hook, onChange }) {
  const { t } = useTranslation('agents')
  return (
    <details className="au-sender" data-testid="au-sender">
      <summary>{t('automations.sender.title')}</summary>
      <p className="dk-hint">{t('automations.sender.hint')}</p>
      <div className="dk-field">
        <label className="dk-label" htmlFor="au-sender-name">{t('automations.sender.name')}</label>
        <input id="au-sender-name" className="dk-input dk-input--mono" value={hook.source || ''} maxLength={64} placeholder="webhook"
          onChange={(e) => onChange({ ...hook, source: e.target.value })} />
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor="au-sender-type">{t('automations.sender.type')}</label>
        <input id="au-sender-type" className="dk-input dk-input--mono" value={hook.eventType || ''} maxLength={128}
          onChange={(e) => onChange({ ...hook, eventType: e.target.value })} />
      </div>
    </details>
  )
}
