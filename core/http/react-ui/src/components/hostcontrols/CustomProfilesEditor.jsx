/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, StatusChip } from '../ui'
import { chatSandboxProfileApi } from '../../utils/api'
import { MAX_CUSTOM, percentOf, phaseOf } from '../../utils/chatSandboxProfile'

const TEXT_FIELDS = ['id', 'title', 'description', 'image']
const NUMBER_FIELDS = ['cpus', 'memory_mib', 'disk_mib']
const TONES = { idle: 'idle', ready: 'ok', pulling: 'accent', failed: 'error', absent: 'warn' }

// The profiles the administrator added, each with its own image. The rows come
// from the owner setting; the admin view only adds the state of a saved image.
// A backend that runs no images lists none there, so a saved profile without a
// state cannot be prepared now.
export default function CustomProfilesEditor({ rows, errors, states, locked, onChange, onAdd, onRemove, onPrepared }) {
  const { t } = useTranslation('chats')
  const tc = (key, options) => t(`sandboxProfile.admin.custom.${key}`, options)
  const [busy, setBusy] = useState('')
  const [failure, setFailure] = useState(null)
  const prepare = async (id) => {
    setBusy(id)
    setFailure(null)
    try {
      await chatSandboxProfileApi.prepare(id)
      onPrepared()
    } catch (error) {
      setFailure({ id, message: error.body?.error?.type === 'no_sandbox_profiles' ? tc('cannotPrepare') : tc('prepareError', { message: error.message }) })
    } finally {
      setBusy('')
    }
  }
  return (
    <div className="sbp__custom">
      <h4 className="sbp__title">{tc('title')}</h4>
      <p className="st-note">{tc('intro')}</p>
      {rows.map((row, i) => {
        const state = states[row.key]
        const phase = state ? phaseOf(state.view) : ''
        return (
          <fieldset key={row.key} className="sbp__row sbp__edit" disabled={locked} data-testid={`sandbox-custom-row-${i}`}>
            <legend className="sbp__meta">{row.title || row.id || tc('new')}</legend>
            {TEXT_FIELDS.map(field => (
              <label key={field} className={`sbp__field sbp__field--${field}`}>
                <span>{tc(`field.${field}`)}</span>
                <input className="dk-input" type="text" value={row[field]} readOnly={field === 'id' && row.saved}
                  spellCheck={field === 'title' || field === 'description'} autoComplete="off"
                  aria-invalid={errors[i] === field || undefined} onChange={e => onChange(row.key, { [field]: e.target.value })}
                  data-testid={`sandbox-custom-${field}`} />
              </label>
            ))}
            <div className="sbp__quota">
              {NUMBER_FIELDS.map(field => (
                <label key={field} className="sbp__field">
                  <span>{tc(`field.${field}`)}</span>
                  <input className="dk-input" type="number" min="0" step="1" inputMode="numeric" value={row[field] || ''} placeholder={tc('providerDefault')}
                    aria-invalid={errors[i] === field || undefined} onChange={e => onChange(row.key, { [field]: Number(e.target.value) })}
                    data-testid={`sandbox-custom-${field}`} />
                </label>
              ))}
            </div>
            <label className="sbp__field">
              <span>{tc('field.tools')}</span>
              <input className="dk-input" type="text" value={row.toolsText} spellCheck={false} autoComplete="off" placeholder={tc('toolsPlaceholder')}
                aria-invalid={errors[i] === 'tools' || undefined} onChange={e => onChange(row.key, { toolsText: e.target.value })}
                data-testid="sandbox-custom-tools" />
            </label>
            {errors[i] && <p className="st-note" role="alert" data-testid="sandbox-custom-error">{tc(`error.${errors[i]}`)}</p>}
            {state && (
              <div className="sbp__state">
                <StatusChip tone={state.view ? TONES[phase] || 'idle' : 'warn'} testId="sandbox-custom-status">
                  {state.view ? tc(`phase.${TONES[phase] ? phase : 'idle'}`, { percent: percentOf(state.view) }) : tc('notOffered')}
                </StatusChip>
                {state.view && !state.edited && phase !== 'ready' && phase !== 'pulling' && (
                  <Button size="sm" busy={busy === row.id} disabled={busy !== ''} onClick={() => prepare(row.id)}>{tc('prepare')}</Button>
                )}
              </div>
            )}
            {phase === 'failed' && state.view.state.error && <p className="sbp__meta sbp__failure" data-testid="sandbox-custom-failure">{state.view.state.error}</p>}
            {failure?.id === row.id && <p className="st-note" role="alert" data-testid="sandbox-custom-prepare-error">{failure.message}</p>}
            <div>
              <Button size="sm" variant="danger-ghost" onClick={() => onRemove(row)} data-testid="sandbox-custom-remove">{tc('remove')}</Button>
            </div>
          </fieldset>
        )
      })}
      <div>
        <Button size="sm" icon="plus" disabled={locked || rows.length >= MAX_CUSTOM} onClick={onAdd} data-testid="sandbox-custom-add">{tc('add')}</Button>
        {rows.length >= MAX_CUSTOM && <span className="sbp__meta"> {tc('limit', { max: MAX_CUSTOM })}</span>}
      </div>
    </div>
  )
}
