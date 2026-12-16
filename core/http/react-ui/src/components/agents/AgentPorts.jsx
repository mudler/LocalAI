/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { FIELD_TYPES } from '../../utils/automationForm'
import { Button } from '../ui'

const TYPES = FIELD_TYPES
const ITEMS = FIELD_TYPES.filter((ty) => ty !== 'list')
const MAX_PORTS = 32

// One list of ports: the fields the agent takes, or gives, as a step of a
// workflow. Each row is a name (no dot), a type and a label.
function PortList({ kind, rows, onChange }) {
  const { t } = useTranslation('agents')
  const set = (i, patch) => onChange(rows.map((r, n) => (n === i ? { ...r, ...patch } : r)))
  return (
    <div className="ag-ports" data-testid={`agent-${kind}`}>
      <h4 className="ag-ports__title">{t(`ports.${kind}`)}</h4>
      <p className="ag-note">{t(`ports.${kind}Hint`)}</p>
      {rows.length > 0 && (
        <ul className="ag-ports__list">
          {rows.map((r, i) => (
            <li key={i} className="ag-ports__row" data-testid={`agent-${kind}-row`}>
              <input className="dk-input dk-input--mono" value={r.path || ''} maxLength={64} spellCheck={false}
                aria-label={t('ports.name')} placeholder={t('ports.namePh')} data-testid={`agent-${kind}-name`}
                onChange={(e) => set(i, { path: e.target.value.replace(/[.\s]/g, '_') })} />
              <span className="dk-select-wrap">
                <select className="dk-select" value={r.type || 'text'} aria-label={t('ports.type')} data-testid={`agent-${kind}-type`}
                  onChange={(e) => set(i, { type: e.target.value, items: e.target.value === 'list' ? r.items || 'text' : undefined })}>
                  {TYPES.map((ty) => <option key={ty} value={ty}>{t(`automations.types.${ty}`)}</option>)}
                </select>
              </span>
              {r.type === 'list' && (
                <span className="dk-select-wrap">
                  <select className="dk-select" value={r.items || 'text'} aria-label={t('ports.items')} onChange={(e) => set(i, { items: e.target.value })}>
                    {ITEMS.map((ty) => <option key={ty} value={ty}>{t(`automations.types.${ty}`)}</option>)}
                  </select>
                </span>
              )}
              <input className="dk-input" value={r.label || ''} maxLength={80} aria-label={t('ports.label')} placeholder={t('ports.labelPh')}
                onChange={(e) => set(i, { label: e.target.value })} />
              <Button size="sm" variant="ghost" icon="close" aria-label={t('ports.remove', { name: r.path || '' })} onClick={() => onChange(rows.filter((_, n) => n !== i))} />
            </li>
          ))}
        </ul>
      )}
      <div>
        <Button size="sm" icon="plus" disabled={rows.length >= MAX_PORTS} data-testid={`agent-${kind}-add`}
          onClick={() => onChange([...rows, { path: '', type: 'text', label: '' }])}>{t('ports.add')}</Button>
      </div>
    </div>
  )
}

// What the agent takes and gives when it is a step of a workflow. The step
// gets one input for each field it takes, and the agent answers with each
// field it gives; without them, it takes its {name} placeholders and gives
// one text, answer.
export default function AgentPorts({ form, updateField }) {
  return (
    <div className="aj-form" data-testid="agent-ports">
      <PortList kind="takes" rows={form.takes || []} onChange={(v) => updateField('takes', v)} />
      <PortList kind="gives" rows={form.gives || []} onChange={(v) => updateField('gives', v)} />
    </div>
  )
}
