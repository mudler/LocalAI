import { useId } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../ui'
import { needsValue, opsFor, patternVerdict } from '../../utils/automationForm'

// "Only when…": one row for each typed condition. fields are the data the
// start gives; a path that none names can be typed. help replaces the line
// under the rows: an empty list means "every time" only for a start, since a
// Filter or a path needs at least one condition. null shows no line.
export default function OnlyWhen({ conditions, fields, onChange, help }) {
  const { t } = useTranslation('agents')
  const list = useId()
  const set = (i, patch) => onChange(conditions.map((c, n) => (n === i ? { ...c, ...patch } : c)))
  const fieldAt = (path) => fields.find((f) => f.path === path)
  const typeAt = (path) => fieldAt(path)?.type
  const opsAt = (path) => opsFor(typeAt(path), fieldAt(path)?.items)
  return (
    <div className="au-conditions" data-testid="au-conditions">
      <datalist id={list}>{fields.map((f) => <option key={f.path} value={f.path}>{f.label || f.path}</option>)}</datalist>
      {conditions.map((c, i) => {
        const field = fieldAt(c.path)
        const ops = opsAt(c.path)
        const rx = c.op === 'matches'
        const verdict = rx ? patternVerdict(c.value, c.ignoreCase, field?.example) : null
        return (
          <div className="au-condition" key={c.id} data-testid="au-condition">
            <input className="dk-input dk-input--mono au-condition__path" list={list} value={c.path} placeholder={t('automations.only.field')}
              aria-label={t('automations.only.field')} autoComplete="off" spellCheck={false}
              onChange={(e) => {
                const allowed = opsAt(e.target.value)
                set(i, { path: e.target.value, op: allowed.includes(c.op) ? c.op : allowed[0] })
              }} />
            <span className="dk-select-wrap">
              <select className="dk-select" value={c.op} aria-label={t('automations.only.operator')} onChange={(e) => set(i, { op: e.target.value })}>
                {(ops.includes(c.op) ? ops : [c.op, ...ops]).map((op) => <option key={op} value={op}>{t(`automations.ops.${op}`)}</option>)}
              </select>
            </span>
            <input className={`dk-input${rx ? ' dk-input--mono' : ''}`} value={needsValue(c.op) ? c.value : ''} disabled={!needsValue(c.op)}
              aria-label={t(rx ? 'automations.only.pattern' : 'automations.only.value')}
              placeholder={rx ? '^room-\\d+$' : t('automations.only.value')} onChange={(e) => set(i, { value: e.target.value })} />
            <Button size="sm" variant="ghost" icon="close" aria-label={t('automations.only.remove')} onClick={() => onChange(conditions.filter((_, n) => n !== i))} />
            {(typeAt(c.path) || 'text') === 'text' && needsValue(c.op) && (
              <label className="aj-check au-condition__note">
                <input type="checkbox" className="dk-check" checked={!!c.ignoreCase} onChange={(e) => set(i, { ignoreCase: e.target.checked })} />
                {t('automations.only.ignoreCase')}
              </label>
            )}
            {verdict && <p className="dk-hint au-condition__note" data-testid="au-verdict">{t(`automations.verdict.${verdict.key}`)}</p>}
            {c.op === 'is_not' && <p className="dk-hint au-condition__note">{t('automations.only.isNot')}</p>}
          </div>
        )
      })}
      <div>
        <Button size="sm" icon="plus" data-testid="au-add-condition" disabled={conditions.length >= 16}
          onClick={() => onChange([...conditions, { id: `c${Date.now()}${conditions.length}`, path: fields[0]?.path || '', op: opsFor(fields[0]?.type, fields[0]?.items)[0], value: '', ignoreCase: false }])}>
          {t('automations.only.add')}
        </Button>
      </div>
      {help !== null && <p className="dk-hint">{help ?? t('automations.only.help')}</p>}
    </div>
  )
}
