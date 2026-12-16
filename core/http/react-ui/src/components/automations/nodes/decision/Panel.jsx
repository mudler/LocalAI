/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useTranslation } from 'react-i18next'
import { CAP_DECISIONS } from '../../../../utils/capabilities'
import ModelPicker from '../../../ModelPicker'
import { newQuestion, QUESTION_TYPES } from './model'

const lines = (list) => (list || []).join('\n')

// A Decision step: the model that decides, and its questions. The input is
// any text or JSON from a step before: an agent's answer or the record of a
// JSON Extractor. A choice gives a text, a score a number, an extraction the
// text of its most confident span.
export default function DecisionPanel({ step, update }) {
  const { t } = useTranslation('agents')
  const c = step.config || {}
  const qs = c.questions || []
  const set = (patch) => update({ config: { ...c, ...patch } })
  const setQ = (i, q) => set({ questions: qs.map((x, j) => (j === i ? q : x)) })
  const setType = (i, type) => {
    const { options: _o, levels: _l, ...rest } = qs[i]
    setQ(i, { ...rest, type, ...(type === 'choice' ? { options: [{ key: '', description: '' }, { key: '', description: '' }] } : {}), ...(type === 'score' ? { levels: ['', ''] } : {}) })
  }
  return (
    <div className="aj-form" data-testid="au-decision">
      <div className="dk-field">
        <span className="dk-label">{t('automations.decision.model')}</span>
        <ModelPicker variant="field" searchable autoSelect={false} allowCustom value={c.model || ''} onChange={(model) => set({ model })} capability={CAP_DECISIONS} />
        <p className="dk-hint">{t('automations.decision.modelHint')}</p>
      </div>
      {qs.map((q, i) => (
        <div key={i} className="dk-field" data-testid={`au-decision-q-${i}`}>
          <input className="dk-input dk-input--mono" value={q.id || ''} spellCheck={false} autoComplete="off" aria-label={t('automations.decision.id')}
            placeholder={t('automations.decision.id')} onChange={(e) => setQ(i, { ...q, id: e.target.value })} />
          <span className="dk-select-wrap">
            <select className="dk-select" value={q.type} aria-label={t('automations.decision.type')} onChange={(e) => setType(i, e.target.value)}>
              {QUESTION_TYPES.map((x) => <option key={x} value={x}>{t(`automations.decision.types.${x}`)}</option>)}
            </select>
          </span>
          <textarea className="dk-textarea" rows={2} value={q.instructions || ''} aria-label={t('automations.decision.instructions')}
            placeholder={t('automations.decision.instructions')} onChange={(e) => setQ(i, { ...q, instructions: e.target.value })} />
          {q.type === 'choice' && (q.options || []).map((o, k) => (
            <div key={k} className="dk-field">
              <input className="dk-input dk-input--mono" value={o.key || ''} spellCheck={false} aria-label={t('automations.decision.optionKey')}
                placeholder={t('automations.decision.optionKey')} onChange={(e) => setQ(i, { ...q, options: q.options.map((x, m) => (m === k ? { ...x, key: e.target.value } : x)) })} />
              <input className="dk-input" value={o.description || ''} aria-label={t('automations.decision.optionDescription')}
                placeholder={t('automations.decision.optionDescription')} onChange={(e) => setQ(i, { ...q, options: q.options.map((x, m) => (m === k ? { ...x, description: e.target.value } : x)) })} />
            </div>
          ))}
          {q.type === 'choice' && (
            <button type="button" className="dk-btn dk-btn--ghost" onClick={() => setQ(i, { ...q, options: [...(q.options || []), { key: '', description: '' }] })}>{t('automations.decision.addOption')}</button>
          )}
          {q.type === 'score' && (
            <div className="dk-field">
              <textarea className="dk-textarea" rows={3} value={lines(q.levels)} aria-label={t('automations.decision.levels')} placeholder={t('automations.decision.levels')}
                onChange={(e) => setQ(i, { ...q, levels: e.target.value.split('\n') })} />
              <p className="dk-hint">{t('automations.decision.levelsHint')}</p>
            </div>
          )}
          {q.type === 'extract' && (
            <label className="aj-check">
              <input type="checkbox" className="dk-check" checked={!!q.required} onChange={(e) => setQ(i, { ...q, required: e.target.checked })} />
              {t('automations.decision.required')}
            </label>
          )}
          <button type="button" className="dk-btn dk-btn--ghost" onClick={() => set({ questions: qs.filter((_, j) => j !== i) })}>{t('automations.decision.remove')}</button>
        </div>
      ))}
      <button type="button" className="dk-btn dk-btn--ghost" data-testid="au-decision-add" onClick={() => set({ questions: [...qs, newQuestion(qs.length + 1)] })}>
        {t('automations.decision.addQuestion')}
      </button>
    </div>
  )
}
