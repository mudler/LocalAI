/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { conditionsPayload, conditionsToForm } from '../../../../utils/automationForm'
import { fieldChoices, resolveField } from '../../../../utils/automationGraph'
import { Segmented } from '../../../ui'
import OnlyWhen from '../../OnlyWhen'


// The fields of one item of the list at path: the fields of its records, or
// "value" for a list of texts, numbers or dates.
function itemFields(fields, path) {
  const list = resolveField(fields, path)
  if (!list) return []
  if (list.items && list.items !== 'record' && list.items !== 'any') return [{ path: 'value', type: list.items }]
  return (list.fields || []).flatMap((f) => fieldChoices(f))
}

// A Filter step: the run goes on only when the conditions hold. With "Keep
// matching items of a list", it tests each item of the list and gives on
// the items that match. A field that no step declares can be typed.
export default function FilterPanel({ step, update, fields }) {
  const { t } = useTranslation('agents')
  const listId = useId()
  const c = step.config || {}
  const set = (patch) => update({ config: { ...c, ...patch } })
  const onItems = c.items !== undefined
  const lists = fields.filter((f) => f.type === 'list' || f.type === 'any')
  const condFields = onItems ? itemFields(fields, (c.items || '').trim()) : fields
  return (
    <div className="aj-form" data-testid="au-filter">
      <Segmented mode="radio" label={t('automations.filter.mode')} value={onItems ? 'items' : 'run'}
        onChange={(v) => set({ items: v === 'items' ? (lists[0]?.path || '') : undefined, when: [] })}
        options={[{ id: 'run', label: t('automations.filter.modeRun') }, { id: 'items', label: t('automations.filter.modeItems') }]} />
      {onItems && (
        <div className="dk-field">
          <label className="dk-label" htmlFor={`au-filter-items-${step.id}`}>{t('automations.filter.list')}</label>
          <datalist id={listId}>{lists.map((f) => <option key={f.path} value={f.path} />)}</datalist>
          <input id={`au-filter-items-${step.id}`} className="dk-input dk-input--mono" list={listId} value={c.items || ''} spellCheck={false} autoComplete="off"
            placeholder="result.messages" data-testid="au-filter-items" onChange={(e) => set({ items: e.target.value })} />
          <p className="dk-hint">{t('automations.filter.listHint')}</p>
        </div>
      )}
      {(c.when || []).length > 1 && (
        <Segmented mode="radio" label={t('automations.paths.match')} value={c.any ? 'any' : 'all'} onChange={(v) => set({ any: v === 'any' })}
          options={[{ id: 'all', label: t('automations.paths.all') }, { id: 'any', label: t('automations.paths.any') }]} />
      )}
      <OnlyWhen conditions={conditionsToForm(c.when, step.id)} fields={condFields} help={t(onItems ? 'automations.filter.helpItems' : 'automations.filter.helpRun')}
        onChange={(list) => set({ when: conditionsPayload(list, condFields, { draft: true }) })} />
    </div>
  )
}
