/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Tag } from '../../../ui'
import { actionOf, changes } from './model'

const text = (v) => (v === undefined ? '' : typeof v === 'string' ? v : JSON.stringify(v))

// One argument of the tool: a value fixed in the step, or, left empty, an
// input that a field of an earlier step fills.
function ArgField({ step, f, value, onSet }) {
  const { t } = useTranslation('agents')
  const id = `au-arg-${step.id}-${f.path}`
  const [raw, setRaw] = useState(() => text(value))
  const [bad, setBad] = useState(false)
  const typed = f.type === 'record' || f.type === 'list'
  const set = (v) => {
    setRaw(v)
    if (v === '') { setBad(false); onSet(undefined); return }
    if (f.type === 'number') { const n = Number(v); setBad(Number.isNaN(n)); if (!Number.isNaN(n)) onSet(n); return }
    if (typed) {
      try { onSet(JSON.parse(v)); setBad(false) } catch { setBad(true) }
      return
    }
    onSet(v)
  }
  return (
    <li className="au-arg" data-testid={`au-arg-${f.path}`}>
      <label className="au-arg__name" htmlFor={id}>
        <code>{f.path}</code>
        <Tag mono>{t(`automations.types.${f.type || 'text'}`, { defaultValue: f.type })}</Tag>
        {f.required && <Tag tone="accent">{t('automations.data.required')}</Tag>}
      </label>
      {(f.description || f.label) && <p className="dk-hint au-arg__desc">{f.description || f.label}</p>}
      {f.type === 'yesno' ? (
        <span className="dk-select-wrap">
          <select id={id} className="dk-select" value={value === undefined ? '' : String(value)} onChange={(e) => onSet(e.target.value === '' ? undefined : e.target.value === 'true')}>
            <option value="">{t('automations.addon.fromStep')}</option>
            <option value="true">{t('automations.addon.yes')}</option>
            <option value="false">{t('automations.addon.no')}</option>
          </select>
        </span>
      ) : typed ? (
        <textarea id={id} className="dk-textarea dk-input--mono" rows={3} value={raw} spellCheck={false}
          placeholder={t('automations.addon.fromStep')} aria-invalid={bad || undefined} onChange={(e) => set(e.target.value)} />
      ) : (
        <input id={id} className={`dk-input${f.type === 'number' ? '' : ' dk-input--mono'}`} inputMode={f.type === 'number' ? 'decimal' : undefined}
          value={raw} spellCheck={false} placeholder={f.example !== undefined ? t('automations.addon.fromStepEg', { value: text(f.example) }) : t('automations.addon.fromStep')}
          aria-invalid={bad || undefined} onChange={(e) => set(e.target.value)} />
      )}
      {bad && <p className="dk-field-error">{t(typed ? 'automations.addon.badJson' : 'automations.addon.badNumber')}</p>}
    </li>
  )
}

// An add-on step: one tool of an installed add-on. The tools come from the
// catalog, grouped by add-on.
export default function AddonPanel({ step, update, ctx }) {
  const { t } = useTranslation('agents')
  const actions = ctx.catalog.actions || []
  const groups = []
  for (const a of actions) {
    let g = groups.find((x) => x.id === a.addon)
    if (!g) groups.push(g = { id: a.addon, title: a.addon_title || a.addon, tools: [] })
    g.tools.push(a)
  }
  const action = actionOf(step, ctx)
  const value = action ? `${action.addon}\u0000${action.name}` : ''
  return (
    <div className="aj-form">
      {actions.length === 0 ? <p className="dk-hint">{t('automations.addon.none')}</p> : (
        <div className="dk-field">
          <label className="dk-label" htmlFor={`au-tool-${step.id}`}>{t('automations.addon.tool')}</label>
          <span className="dk-select-wrap">
            <select id={`au-tool-${step.id}`} className="dk-select" value={value} data-testid="au-tool-pick" onChange={(e) => {
              const [addon, tool] = e.target.value.split('\u0000')
              update({ config: { addon, tool, args: {} } })
            }}>
              {!action && <option value="">{t('automations.addon.pick')}</option>}
              {groups.map((g) => (
                <optgroup key={g.id} label={g.title}>
                  {g.tools.map((a) => <option key={a.name} value={`${a.addon}\u0000${a.name}`}>{a.name}</option>)}
                </optgroup>
              ))}
            </select>
          </span>
          {action?.description && <p className="dk-hint">{action.description}</p>}
          {action && <p className="dk-hint">{t(changes(action) ? 'automations.addon.changes' : 'automations.addon.reads')}</p>}
        </div>
      )}
      {action && (action.inputs || []).length > 0 && (
        <section className="au-args" data-testid="au-args">
          <h3>{t('automations.addon.args')}</h3>
          <p className="dk-hint">{t('automations.addon.argsHint')}</p>
          <ul className="au-args__list">
            {action.inputs.map((f) => (
              <ArgField key={`${action.addon}/${action.name}/${f.path}`} step={step} f={f} value={step.config?.args?.[f.path]}
                onSet={(v) => {
                  const args = { ...(step.config?.args || {}) }
                  if (v === undefined) delete args[f.path]
                  else args[f.path] = v
                  update({ config: { ...step.config, args } })
                }} />
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}
