/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import { apiUrl } from '../../utils/basePath'
import { modelsApi } from '../../utils/api'
import { asksFor, bindingNote, delegationRequest } from '../../addons/delegationCalls'

async function send(call) {
  const r = delegationRequest(call)
  const res = await fetch(apiUrl(r.path), {
    method: r.method, headers: r.headers, credentials: 'same-origin',
    ...(r.body ? { body: JSON.stringify(r.body) } : {}),
  })
  let data = null
  try { data = await res.json() } catch (_e) { data = null }
  if (!res.ok) {
    const err = new Error(data?.error?.message || `HTTP ${res.status}`)
    err.status = res.status
    throw err
  }
  return data
}

// The choices a person makes for an add-on that asks to act for them: one of
// their connections, which the add-on may message and whose answers it may
// read, and one model it may run for them. The server keeps the choice per
// person and checks it at every call of the add-on; Stop takes it back.
export default function AddonDelegation({ app }) {
  const { t } = useTranslation('addons')
  const asks = asksFor(app.delegable)
  const bindingId = useId(), modelId = useId()
  const [view, setView] = useState(null)
  const [models, setModels] = useState([])
  const [draft, setDraft] = useState({ binding: '', model: '' })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)

  const take = useCallback((v) => {
    setView(v)
    setDraft({ binding: v?.binding || '', model: v?.model || '' })
  }, [])

  useEffect(() => {
    if (!asks.connection && !asks.model) return () => {}
    let live = true
    setError('')
    send({ op: 'get', addonId: app.id })
      .then(v => { if (live) take(v) })
      .catch(() => { if (live) setError(t('delegation.loadFailed')) })
    if (asks.model) {
      modelsApi.listV1()
        .then(r => { if (live) setModels((r?.data || []).map(m => m.id).filter(Boolean)) })
        .catch(() => { if (live) setModels([]) })
    }
    return () => { live = false }
  }, [app.id, asks.connection, asks.model, take, t])

  if (!asks.connection && !asks.model) return null

  const run = async (call) => {
    setBusy(true); setError(''); setSaved(false)
    try {
      take(await send(call))
      setSaved(true)
    } catch (e) {
      setError(e.status === 403 ? t('delegation.ownSession') : (e.message || t('delegation.saveFailed')))
    } finally {
      setBusy(false)
    }
  }

  const bindings = view?.bindings || []
  const chosen = bindings.find(b => b.id === draft.binding)
  const note = bindingNote(chosen)
  const changed = view && (draft.binding !== (view.binding || '') || draft.model !== (view.model || ''))
  const modelChoices = draft.model && !models.includes(draft.model) ? [draft.model, ...models] : models

  return (
    <section className="ao-pane__section" aria-labelledby="ao-pane-delegation" data-testid="app-delegation">
      <h3 className="ao-section__title" id="ao-pane-delegation">{t('delegation.title')}</h3>
      <p className="ao-quiet ao-pane__text">{t('delegation.intro')}</p>
      {asks.connection && (
        <div className="ao-field">
          <label htmlFor={bindingId}>{t('delegation.connection')}</label>
          <select id={bindingId} className="dk-select" value={draft.binding} disabled={busy || !view} onChange={(e) => setDraft(d => ({ ...d, binding: e.target.value }))} data-testid="delegation-binding">
            <option value="">{t('delegation.none')}</option>
            {bindings.map(b => <option key={b.id} value={b.id}>{b.name ? `${b.name} (${b.kind})` : b.kind}</option>)}
          </select>
          {view && bindings.length === 0 && <p className="ao-quiet">{t('delegation.noConnections')}</p>}
          {note && <p className="ao-quiet" data-testid="delegation-binding-note">{t(`delegation.note.${note}`)}</p>}
        </div>
      )}
      {asks.model && (
        <div className="ao-field">
          <label htmlFor={modelId}>{t('delegation.model')}</label>
          <select id={modelId} className="dk-select" value={draft.model} disabled={busy || !view} onChange={(e) => setDraft(d => ({ ...d, model: e.target.value }))} data-testid="delegation-model">
            <option value="">{t('delegation.none')}</option>
            {modelChoices.map(m => <option key={m} value={m}>{m}</option>)}
          </select>
          <p className="ao-quiet">{t('delegation.modelNote')}</p>
        </div>
      )}
      {error && <Callout tone="error" role="alert" className="ao-callout" testId="delegation-error">{error}</Callout>}
      {saved && !error && !changed && <p className="ao-quiet" role="status" data-testid="delegation-saved">{t('delegation.saved')}</p>}
      <div className="ao-pane__acts">
        <Button size="sm" disabled={busy || !changed} onClick={() => run({ op: 'set', addonId: app.id, ...draft })} data-testid="delegation-save">{t('delegation.save')}</Button>
        {view?.delegation && <Button variant="ghost" size="sm" disabled={busy} onClick={() => run({ op: 'clear', addonId: app.id })} data-testid="delegation-stop">{t('delegation.stop')}</Button>}
      </div>
    </section>
  )
}
