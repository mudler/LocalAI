import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Segmented } from '../ui'
import { FIELD_TYPES, readSample } from '../../utils/automationForm'

// What a webhook call sends, defined by the person: from a pasted sample, from
// a test request once the address exists, or by hand.
export default function WebhookData({ data, onChange }) {
  const { t } = useTranslation('agents')
  const [error, setError] = useState('')
  const set = (patch) => onChange({ ...data, ...patch })
  const setField = (i, patch) => set({ fields: data.fields.map((f, n) => (n === i ? { ...f, ...patch } : f)) })
  const read = () => {
    const got = readSample(data.text)
    if (got.error) { setError(got.error); return }
    setError('')
    set({ sample: got.sample, fields: got.fields.map((f) => ({ ...f, required: data.fields.find((x) => x.path === f.path)?.required || false })) })
  }
  return (
    <div className="aj-form">
      <div>
        <Segmented mode="radio" label={t('automations.data.from')} value={data.from} onChange={(from) => set({ from })}
          itemTestId="au-data-" options={['paste', 'test', 'hand'].map((id) => ({ id, label: t(`automations.data.${id}`) }))} />
      </div>
      {data.from === 'paste' && (
        <div className="dk-field">
          <label className="dk-label" htmlFor="au-sample">{t('automations.data.sample')}</label>
          <textarea id="au-sample" className="dk-textarea dk-input--mono" rows={5} value={data.text} spellCheck={false}
            placeholder={'{"kind": "meeting room", "name": "Sam"}'} onChange={(e) => set({ text: e.target.value })} />
          <div><Button size="sm" onClick={read} data-testid="au-read">{t('automations.data.read')}</Button></div>
          {error
            ? <p className="dk-field-error" role="alert">{t(`automations.data.error.${error}`)}</p>
            : <p className="dk-hint">{t('automations.data.sampleHint')}</p>}
        </div>
      )}
      {data.from === 'test' && <p className="dk-hint" data-testid="au-test-later">{t('automations.data.testLater')}</p>}
      {data.fields.length === 0 && <p className="dk-hint">{t('automations.data.none')}</p>}
      {data.fields.map((f, i) => (
        <div className="au-payload-field" key={i} data-testid="au-field">
          <input className="dk-input dk-input--mono" value={f.path} aria-label={t('automations.data.path')} placeholder={t('automations.data.path')}
            spellCheck={false} onChange={(e) => setField(i, { path: e.target.value })} />
          <span className="dk-select-wrap">
            <select className="dk-select" value={f.type} aria-label={t('automations.data.type')} onChange={(e) => setField(i, { type: e.target.value })}>
              {FIELD_TYPES.map((x) => <option key={x} value={x}>{t(`automations.types.${x}`)}</option>)}
            </select>
          </span>
          <label className="aj-check">
            <input type="checkbox" className="dk-check" checked={!!f.required} onChange={(e) => setField(i, { required: e.target.checked })} />
            {t('automations.data.required')}
          </label>
          <Button size="sm" variant="ghost" icon="close" aria-label={t('automations.data.remove', { path: f.path })}
            onClick={() => set({ fields: data.fields.filter((_, n) => n !== i) })} />
        </div>
      ))}
      {data.from === 'hand' && (
        <div><Button size="sm" icon="plus" data-testid="au-add-field" onClick={() => set({ fields: [...data.fields, { path: '', type: 'text', required: false }] })}>{t('automations.data.add')}</Button></div>
      )}
    </div>
  )
}
