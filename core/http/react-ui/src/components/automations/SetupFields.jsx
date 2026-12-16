/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { CONNECTIONS_PATH } from '../../utils/connectionsTabs'
import { Button, Callout } from '../ui'

// What a start of an add-on event has to choose, such as the connection to
// read. The items, their labels and their values all come from the add-on's
// declaration and from its answer to describe.
export default function SetupFields({ event, values, onChange, describe }) {
  const { t } = useTranslation('agents')
  if (!event?.setup?.length) return null
  const set = (item, value) => {
    const next = { ...values, [item.name]: value }
    // What the add-on lists belongs to a connection: another one starts over.
    if (item.type === 'connection') for (const s of event.setup) if (s.from === 'describe') delete next[s.name]
    onChange(next)
  }
  return (
    <div className="aj-form" data-testid="au-setup-fields">
      {event.setup.map((item) => {
        const id = `au-setup-${item.name}`
        const value = values?.[item.name] || ''
        const listed = item.from === 'describe'
        const choices = item.choices || []
        // A stored value stays selectable while its list is not here.
        const options = value && !choices.some((c) => c.id === value) ? [{ id: value, label: value }, ...choices] : choices
        const waiting = listed && describe.state === 'connection'
        const loading = listed && describe.state === 'loading' && !choices.length
        return (
          <div className="dk-field" key={item.name}>
            <label className="dk-label" htmlFor={id}>
              {item.label || item.name}{item.optional ? ` ${t('automations.eventSetup.optional')}` : ''}
            </label>
            {item.type === 'text' ? (
              <input id={id} className="dk-input" value={value} maxLength={500} onChange={(e) => set(item, e.target.value)} />
            ) : (
              <span className="dk-select-wrap">
                <select id={id} className="dk-select" value={value} disabled={waiting || loading} onChange={(e) => set(item, e.target.value)}>
                  <option value="">{t(loading ? 'automations.eventSetup.loading' : 'automations.eventSetup.pick')}</option>
                  {options.map((c) => <option key={c.id} value={c.id}>{c.label || c.id}</option>)}
                </select>
              </span>
            )}
            {item.description && <p className="dk-hint">{item.description}</p>}
            {waiting && <p className="dk-hint">{t('automations.eventSetup.connectionFirst')}</p>}
            {item.type === 'connection' && !choices.length && (
              <p className="dk-hint" data-testid="au-setup-noconnection">
                {t('automations.eventSetup.noConnection')} <Link to={CONNECTIONS_PATH}>{t('automations.eventSetup.addConnection')}</Link>
              </p>
            )}
          </div>
        )
      })}
      {describe.state === 'error' && (
        <Callout tone="warn" testId="au-describe-error" actions={<Button size="sm" onClick={describe.retry}>{t('automations.eventSetup.retry')}</Button>}>
          {t('automations.eventSetup.describeFailed', { message: describe.error })}
        </Callout>
      )}
    </div>
  )
}
