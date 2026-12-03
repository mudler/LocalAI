/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import { apiUrl } from '../../utils/basePath'
import { modelsApi } from '../../utils/api'
import { allowedTools, asksFor, bindingNote, defaultTools, delegationRequest, toolOptions, unchangedTools } from '../../addons/delegationCalls'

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
    err.type = data?.error?.type || ''
    throw err
  }
  return data
}

// The choices a person makes for an add-on that asks to act for them: one of
// their connections, which the add-on may message and whose answers it may
// read, one model it may run for them, and one of their saved agents it may
// run with the tools they allow. The server keeps the choice per
// person and checks it at every call of the add-on; Stop takes it back.
export default function AddonDelegation({ app }) {
  const { t } = useTranslation('addons')
  const asks = asksFor(app.delegable)
  const bindingId = useId(), modelId = useId(), agentId = useId()
  const [view, setView] = useState(null)
  const [models, setModels] = useState([])
  const [draft, setDraft] = useState({ binding: '', model: '', agent: '', agentTools: [] })
  // The tools of the agent in the draft, read when the person picks another.
  const [choices, setChoices] = useState({ agent: '', tools: [], acts: [] })
  // The agent changed since the person read its tools: they review again.
  const [stale, setStale] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  // The agent the person picked last: a slow read for an earlier pick is dropped.
  const picked = useRef('')

  const take = useCallback((v) => {
    setView(v)
    const agent = v?.agentGone ? '' : (v?.agent || '')
    setDraft({ binding: v?.binding || '', model: v?.model || '', agent, agentTools: agent ? allowedTools(v?.toolChoices, v?.agentTools) : [] })
    setChoices({ agent, tools: agent ? toolOptions(v?.toolChoices) : [], acts: agent ? (v?.toolActs || []) : [] })
  }, [])

  useEffect(() => {
    if (!asks.connection && !asks.model && !asks.agent) return () => {}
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
  }, [app.id, asks.connection, asks.model, asks.agent, take, t])

  if (!asks.connection && !asks.model && !asks.agent) return null

  const pickAgent = async (agent) => {
    picked.current = agent
    setDraft(d => ({ ...d, agent, agentTools: [] }))
    setChoices({ agent, tools: [], acts: [] })
    setStale(false)
    if (!agent) return
    try {
      const v = await send({ op: 'get', addonId: app.id, agent })
      if (picked.current !== agent) return
      const tools = toolOptions(v?.toolChoices)
      setChoices({ agent, tools, acts: v?.toolActs || [] })
      // The tools that only read start on; the others stay off.
      setDraft(d => d.agent === agent ? { ...d, agentTools: defaultTools(tools) } : d)
    } catch (_e) {
      setError(t('delegation.loadFailed'))
    }
  }
  const toggleTool = (tool, on) => setDraft(d => ({
    ...d, agentTools: on ? [...new Set([...d.agentTools, tool])].sort() : d.agentTools.filter(x => x !== tool),
  }))

  const run = async (call) => {
    setBusy(true); setError(''); setSaved(false); setStale(false)
    try {
      take(await send(call))
      setSaved(true)
    } catch (e) {
      if (e.type === 'choice_changed' && call.agent) {
        // Read the agent's tools again. A tick stays only on a tool that is
        // the same as the person saw it; a changed tool is off until they
        // tick it again. Nothing is saved until they save again.
        setStale(true)
        try {
          const v = await send({ op: 'get', addonId: app.id, agent: call.agent })
          const tools = toolOptions(v?.toolChoices)
          setChoices({ agent: call.agent, tools, acts: v?.toolActs || [] })
          const same = unchangedTools(call.toolChoices, tools)
          setDraft(d => d.agent === call.agent ? { ...d, agentTools: allowedTools(tools, d.agentTools).filter(n => same.has(n)) } : d)
        } catch (_e) {
          setError(t('delegation.loadFailed'))
        }
      } else {
        setError(e.status === 403 ? t('delegation.ownSession') : (e.message || t('delegation.saveFailed')))
      }
    } finally {
      setBusy(false)
    }
  }

  const bindings = view?.bindings || []
  const chosen = bindings.find(b => b.id === draft.binding)
  const note = bindingNote(chosen)
  const agents = view?.agents || []
  const keptTools = view?.agentGone ? [] : allowedTools(view?.toolChoices, view?.agentTools)
  // A choice the server asks to confirm again can be saved as it is.
  const reconfirm = Boolean(view?.reconfirm) && !view?.agentGone && draft.agent === (view?.agent || '')
  const changed = view && (reconfirm || stale || draft.binding !== (view.binding || '') || draft.model !== (view.model || '') ||
    draft.agent !== (view.agentGone ? '' : (view.agent || '')) || draft.agentTools.join('\n') !== keptTools.join('\n') ||
    (view.agentTools || []).length !== keptTools.length)
  const toolsChanged = reconfirm ? (view?.toolsChanged || []) : []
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
      {asks.agent && (
        <div className="ao-field">
          <label htmlFor={agentId}>{t('delegation.agent')}</label>
          <select id={agentId} className="dk-select" value={draft.agent} disabled={busy || !view} onChange={(e) => pickAgent(e.target.value)} data-testid="delegation-agent">
            <option value="">{t('delegation.none')}</option>
            {agents.map(a => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}
          </select>
          {view && agents.length === 0 && <p className="ao-quiet">{t('delegation.noAgents')}</p>}
          {view?.agentGone && <p className="ao-quiet" data-testid="delegation-agent-gone">{t('delegation.agentGone')}</p>}
          {reconfirm && (
            <Callout tone="warn" className="ao-callout" testId="delegation-reconfirm">
              <p>{t('delegation.reconfirm')}</p>
              {toolsChanged.length > 0 && (
                <p data-testid="delegation-tools-changed">
                  {t('delegation.toolsChanged')}{' '}
                  {toolsChanged.map((x, i) => <span key={x}>{i > 0 && ', '}<code>{x}</code></span>)}
                </p>
              )}
            </Callout>
          )}
          {draft.agent && (
            <fieldset className="ao-field ao-tools" data-testid="delegation-agent-tools">
              <legend>{t('delegation.agentTools')}</legend>
              <p className="ao-quiet">{t('delegation.agentToolsNote')}</p>
              {choices.agent === draft.agent && choices.tools.length === 0 && <p className="ao-quiet">{t('delegation.noTools')}</p>}
              {choices.agent === draft.agent && choices.tools.map(tool => (
                <label key={tool.name}>
                  <input type="checkbox" className="dk-check" checked={draft.agentTools.includes(tool.name)} disabled={busy} onChange={(e) => toggleTool(tool.name, e.target.checked)} data-testid={`delegation-tool-${tool.name}`} />
                  {' '}<code>{tool.name}</code>
                  {tool.writes && <span className="ao-tools__writes" data-testid={`delegation-tool-writes-${tool.name}`}>{t('delegation.toolWrites')}</span>}
                </label>
              ))}
            </fieldset>
          )}
          <p className="ao-quiet">{t('delegation.agentNote')}</p>
        </div>
      )}
      {stale && <Callout tone="warn" role="alert" className="ao-callout" testId="delegation-stale">{t('delegation.stale')}</Callout>}
      {error && <Callout tone="error" role="alert" className="ao-callout" testId="delegation-error">{error}</Callout>}
      {saved && !error && !changed && <p className="ao-quiet" role="status" data-testid="delegation-saved">{t('delegation.saved')}</p>}
      <div className="ao-pane__acts">
        <Button size="sm" disabled={busy || !changed} onClick={() => run({ op: 'set', addonId: app.id, ...draft, toolChoices: choices.agent === draft.agent ? choices.tools : [], toolActs: choices.agent === draft.agent ? choices.acts : [] })} data-testid="delegation-save">{t('delegation.save')}</Button>
        {view?.delegation && <Button variant="ghost" size="sm" disabled={busy} onClick={() => run({ op: 'clear', addonId: app.id })} data-testid="delegation-stop">{t('delegation.stop')}</Button>}
      </div>
    </section>
  )
}
