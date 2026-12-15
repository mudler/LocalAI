/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { CAP_CHAT } from '../../../../utils/capabilities'
import ModelPicker from '../../../ModelPicker'
import { ITEMS, MAX_DEPTH, TYPES } from './model'

const holdsRecords = (f) => f.type === 'record' || (f.type === 'list' && f.items === 'record')

// The rows of one level of the schema: a name, a type, whether it is
// required, the values of a text that must be one of a few, and, for a record
// or a list of records, the rows of the level below.
function Rows({ rows, onChange, depth, id }) {
  const { t } = useTranslation('agents')
  const setRow = (i, patch) => onChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  const setType = (i, type) => {
    const { enum: _e, items: _i, fields: _f, ...rest } = rows[i]
    setRow0(i, { ...rest, type, ...(type === 'list' ? { items: 'text' } : {}), ...(type === 'record' ? { fields: [{ name: '', type: 'text' }] } : {}) })
  }
  const setRow0 = (i, row) => onChange(rows.map((r, j) => (j === i ? row : r)))
  const setItems = (i, items) => {
    const { fields: _f, ...rest } = rows[i]
    setRow0(i, { ...rest, items, ...(items === 'record' ? { fields: [{ name: '', type: 'text' }] } : {}) })
  }
  return (
    <div className="aj-form" data-testid={`au-extractor-rows-${id}`}>
      {rows.map((f, i) => (
        <div key={i} className="dk-field" data-testid={`au-extractor-field-${id}-${i}`}>
          <input className="dk-input dk-input--mono" value={f.name || ''} spellCheck={false} autoComplete="off" aria-label={t('automations.extractor.name')}
            placeholder={t('automations.extractor.name')} onChange={(e) => setRow(i, { name: e.target.value })} />
          <span className="dk-select-wrap">
            <select className="dk-select" value={f.type || 'text'} aria-label={t('automations.extractor.type')} onChange={(e) => setType(i, e.target.value)}>
              {TYPES.filter((x) => x !== 'record' || depth < MAX_DEPTH).map((x) => <option key={x} value={x}>{t(`automations.extractor.types.${x}`)}</option>)}
            </select>
          </span>
          {f.type === 'list' && (
            <span className="dk-select-wrap">
              <select className="dk-select" value={f.items || 'text'} aria-label={t('automations.extractor.items')} onChange={(e) => setItems(i, e.target.value)}>
                {ITEMS.filter((x) => x !== 'record' || depth < MAX_DEPTH).map((x) => <option key={x} value={x}>{t(`automations.extractor.types.${x}`)}</option>)}
              </select>
            </span>
          )}
          <label className="aj-check">
            <input type="checkbox" className="dk-check" checked={!!f.required} onChange={(e) => setRow(i, { required: e.target.checked })} />
            {t('automations.extractor.required')}
          </label>
          {f.type === 'text' && (
            <input className="dk-input" value={(f.enum || []).join(', ')} spellCheck={false} autoComplete="off" aria-label={t('automations.extractor.enum')}
              placeholder={t('automations.extractor.enumPlaceholder')}
              onChange={(e) => {
                const { enum: _e, ...rest } = f
                const raw = e.target.value
                const values = raw.split(',').map((v) => v.trim()).filter(Boolean)
                // An enum with no values yet stays an enum, so the editor can say so.
                onChange(rows.map((r, j) => (j === i ? (raw.trim() === '' && !f.enum ? rest : { ...rest, enum: values }) : r)))
              }} />
          )}
          {holdsRecords(f) && <Rows rows={f.fields || []} depth={depth + 1} id={`${id}-${i}`} onChange={(fields) => setRow(i, { fields })} />}
          <button type="button" className="dk-btn dk-btn--ghost" onClick={() => onChange(rows.filter((_, j) => j !== i))}>{t('automations.extractor.remove')}</button>
        </div>
      ))}
      <button type="button" className="dk-btn dk-btn--ghost" data-testid={`au-extractor-add-${id}`} onClick={() => onChange([...rows, { name: '', type: 'text' }])}>
        {t('automations.extractor.addField')}
      </button>
    </div>
  )
}

// A JSON Extractor step: which model reads the text, the schema of the JSON
// it must give, and whether the call is constrained to it and repaired.
export default function ExtractorPanel({ step, update }) {
  const { t } = useTranslation('agents')
  const c = step.config || {}
  const set = (patch) => update({ config: { ...c, ...patch } })
  return (
    <div className="aj-form" data-testid="au-extractor">
      <div className="dk-field">
        <span className="dk-label">{t('automations.extractor.model')}</span>
        <ModelPicker variant="field" searchable autoSelect={false} value={c.model || ''} onChange={(model) => set({ model })} capability={CAP_CHAT} />
      </div>
      <div className="dk-field">
        <label className="dk-label" htmlFor={`au-extractor-instr-${step.id}`}>{t('automations.extractor.instructions')}</label>
        <textarea id={`au-extractor-instr-${step.id}`} className="dk-textarea" rows={3} value={c.instructions || ''} onChange={(e) => set({ instructions: e.target.value })} />
        <p className="dk-hint">{t('automations.extractor.instructionsHint')}</p>
      </div>
      <div className="dk-field">
        <span className="dk-label">{t('automations.extractor.schema')}</span>
        <Rows rows={c.schema || []} depth={1} id="root" onChange={(schema) => set({ schema })} />
      </div>
      <label className="aj-check">
        <input type="checkbox" className="dk-check" checked={!!c.force} data-testid="au-extractor-force" onChange={(e) => set({ force: e.target.checked })} />
        {t('automations.extractor.force')}
      </label>
      <label className="aj-check">
        <input type="checkbox" className="dk-check" checked={!!c.repair} data-testid="au-extractor-repair" onChange={(e) => set({ repair: e.target.checked })} />
        {t('automations.extractor.repair')}
      </label>
    </div>
  )
}
