/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { conditionsPayload, conditionsToForm } from '../../../../utils/automationForm'
import { Button, Segmented } from '../../../ui'
import OnlyWhen from '../../OnlyWhen'
import { ELSE } from './model'

const MAX_PATHS = 8

// The next free id of a path: a, b, c… (never "else").
function nextId(paths) {
  for (let i = 0; i < 26; i++) {
    const id = String.fromCharCode(97 + i)
    if (!paths.some((p) => p.id === id)) return id
  }
  return `p${paths.length + 1}`
}

// A Paths step: one card for each path with its conditions, then "Anything
// else". The fields the conditions read come from the steps before it; the
// editor joins each to its step.
export default function PathsPanel({ step, update, fields }) {
  const { t } = useTranslation('agents')
  const c = step.config || {}
  const paths = c.paths || []
  const set = (patch) => update({ config: { ...c, ...patch } })
  const setPath = (i, patch) => set({ paths: paths.map((p, n) => (n === i ? { ...p, ...patch } : p)) })
  return (
    <div className="aj-form" data-testid="au-paths">
      {paths.map((p, i) => (
        <div className="au-rule" key={p.id || i} data-testid="au-path">
          <div className="au-rule__head">
            <span className="au-rule__tag" aria-hidden="true">{p.id}</span>
            <input className="dk-input" value={p.label || ''} placeholder={t('automations.paths.label', { n: i + 1 })} aria-label={t('automations.paths.labelName', { n: i + 1 })}
              maxLength={60} onChange={(e) => setPath(i, { label: e.target.value })} />
            <Button size="sm" variant="ghost" icon="close" aria-label={t('automations.paths.remove', { n: i + 1 })} disabled={paths.length <= 1}
              onClick={() => set({ paths: paths.filter((_, n) => n !== i) })} />
          </div>
          {(p.when || []).length > 1 && (
            <Segmented mode="radio" label={t('automations.paths.match')} value={p.any ? 'any' : 'all'} onChange={(v) => setPath(i, { any: v === 'any' })}
              options={[{ id: 'all', label: t('automations.paths.all') }, { id: 'any', label: t('automations.paths.any') }]} />
          )}
          <OnlyWhen conditions={conditionsToForm(p.when, p.id)} fields={fields} help={null} onChange={(list) => setPath(i, { when: conditionsPayload(list, fields, { draft: true }) })} />
        </div>
      ))}
      <div>
        <Button size="sm" icon="plus" disabled={paths.length >= MAX_PATHS} data-testid="au-add-path"
          onClick={() => set({ paths: [...paths, { id: nextId(paths), label: '', when: [] }] })}>{t('automations.paths.add')}</Button>
      </div>
      <label className="aj-check">
        <input type="checkbox" className="dk-check" checked={!!c.else} onChange={(e) => set({ else: e.target.checked })} />
        {t('automations.paths.else')}
      </label>
      <details className="au-mini-adv">
        <summary>{t('automations.advanced')}</summary>
        <label className="aj-check">
          <input type="checkbox" className="dk-check" checked={!!c.every} onChange={(e) => set({ every: e.target.checked })} />
          {t('automations.paths.every')}
        </label>
        <p className="dk-hint">{t('automations.paths.everyHint')}</p>
      </details>
      <p className="dk-hint">{t('automations.paths.help', { other: ELSE })}</p>
    </div>
  )
}
