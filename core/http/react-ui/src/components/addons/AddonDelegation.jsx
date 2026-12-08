/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout } from '../ui'
import { apiUrl } from '../../utils/basePath'
import { modelsApi } from '../../utils/api'
import { emitSetupChanged } from '../../addons/setupEvents'
import { MAX_AGENTS, allowedTools, asksFor, bindingNote, defaultTools, delegationRequest, toolOptions, unchangedTools } from '../../addons/delegationCalls'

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
  // A change of the setup tells the add-on's open pages to read it again.
  if (r.method !== 'GET') emitSetupChanged(call.addonId)
  return data
}

// The choices a person makes for an add-on that asks to act for them: one of
// their connections, which the add-on may message and whose answers it may
// read, one model it may run for them, and saved agents of theirs it may run,
// each with the tools they allow for it. The server keeps the choice per
// person and checks it at every call of the add-on; Stop takes it back.
// A row of the draft is one agent and its ticked tools. There is always at
// least one row, empty while no agent is chosen.
let lastKey = 0
const row = (agent = '', agentTools = []) => ({ key: ++lastKey, agent, agentTools })

// keptAgents are the stored agents that still exist, as the server holds them.
const keptAgents = (v) => (v?.delegatedAgents || []).filter(a => !a.agentGone)

// toolsOf reads the tools and the grants of one agent.
const toolsOf = (v) => ({ tools: toolOptions(v?.toolChoices), acts: v?.toolActs || [], unavailable: Boolean(v?.toolChoicesUnavailable) })

// keptAsStored stands for the tools of a stored agent that cannot be read: the
// allowed names, which a save sends back as they are.
const keptAsStored = (a) => ({ tools: toolOptions(a.agentTools), acts: [], unavailable: true })

const same = (a, b) => a.join('\n') === b.join('\n')

export default function AddonDelegation({ app }) {
  const { t } = useTranslation('addons')
  const asks = asksFor(app.delegable)
  const anyAsk = asks.connection || asks.model || asks.agent || asks.conversations || asks.inbox
  const bindingId = useId(), modelId = useId(), agentId = useId()
  const [view, setView] = useState(null)
  const [models, setModels] = useState([])
  const [draft, setDraft] = useState(() => ({ binding: '', model: '', agents: [row()], toolCalls: false, conversations: false, inbox: false }))
  // The tools and grants of each agent in the draft, by agent ID.
  const [choices, setChoices] = useState({})
  // An agent changed since the person read its tools: they review again.
  const [stale, setStale] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  // The agent picked last in each row: a slow read for an earlier pick is
  // dropped.
  const picked = useRef({})

  // take shows what the server holds. Nothing changes until the tools of
  // every chosen agent are read, so a save never drops ticks that had not
  // arrived yet.
  const take = useCallback(async (v) => {
    const kept = keptAgents(v)
    const known = {}
    await Promise.all(kept.map(async (a) => {
      // One agent that cannot be read must not take the page, and with it the
      // other agents and Stop, away.
      let read = null
      if (!a.toolsUnavailable) {
        try {
          read = toolsOf(a.agent === v.agent ? v : await send({ op: 'get', addonId: app.id, agent: a.agent }))
        } catch (_e) {
          read = null
        }
      }
      known[a.agent] = read && !read.unavailable ? read : keptAsStored(a)
    }))
    setView(v)
    setChoices(known)
    const agents = kept.map(a => row(a.agent, allowedTools(known[a.agent].tools, a.agentTools)))
    setDraft({ binding: v?.binding || '', model: v?.model || '', agents: agents.length ? agents : [row()], toolCalls: Boolean(v?.toolCalls), conversations: Boolean(v?.conversations), inbox: Boolean(v?.inbox) })
  }, [app.id])

  useEffect(() => {
    if (!anyAsk) return () => {}
    let live = true
    setError('')
    send({ op: 'get', addonId: app.id })
      .then(v => (live ? take(v) : null))
      .catch(() => { if (live) setError(t('delegation.loadFailed')) })
    if (asks.model) {
      modelsApi.listV1()
        .then(r => { if (live) setModels((r?.data || []).map(m => m.id).filter(Boolean)) })
        .catch(() => { if (live) setModels([]) })
    }
    return () => { live = false }
  }, [app.id, anyAsk, asks.model, take, t])

  if (!anyAsk) return null

  const setRow = (key, change) => setDraft(d => ({ ...d, agents: d.agents.map(r => r.key === key ? { ...r, ...change(r) } : r) }))

  const pickAgent = async (key, agent) => {
    picked.current[key] = agent
    setRow(key, () => ({ agent, agentTools: [] }))
    setChoices(c => { const next = { ...c }; delete next[agent]; return next })
    setStale(false)
    if (!agent) return
    try {
      const read = toolsOf(await send({ op: 'get', addonId: app.id, agent }))
      if (picked.current[key] !== agent) return
      setChoices(c => ({ ...c, [agent]: read }))
      // The tools that only read start on; the others stay off.
      setRow(key, r => r.agent === agent ? { agentTools: defaultTools(read.tools) } : {})
    } catch (_e) {
      setError(t('delegation.loadFailed'))
    }
  }
  const toggleTool = (key, tool, on) => setRow(key, r => ({
    agentTools: on ? [...new Set([...r.agentTools, tool])].sort() : r.agentTools.filter(x => x !== tool),
  }))
  const addAgent = () => setDraft(d => ({ ...d, agents: [...d.agents, row()] }))
  const removeAgent = (key) => setDraft(d => ({ ...d, agents: d.agents.filter(r => r.key !== key) }))

  const run = async (call) => {
    setBusy(true); setError(''); setSaved(false); setStale(false)
    try {
      await take(await send(call))
      setSaved(true)
    } catch (e) {
      if (e.type === 'choice_changed' && call.agents?.length) {
        // The server does not say which agent changed: read them all again. A
        // tick stays only on a tool that is the same as the person saw it; a
        // changed tool is off until they tick it again. Nothing is saved
        // until they save again.
        setStale(true)
        try {
          await Promise.all(call.agents.map(async (a) => {
            const read = toolsOf(await send({ op: 'get', addonId: app.id, agent: a.agent }))
            if (read.unavailable) return
            const unchanged = unchangedTools(a.toolChoices, read.tools)
            setChoices(c => ({ ...c, [a.agent]: read }))
            setDraft(d => ({ ...d, agents: d.agents.map(r => r.agent === a.agent
              ? { ...r, agentTools: allowedTools(read.tools, r.agentTools).filter(n => unchanged.has(n)) }
              : r) }))
          }))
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
  const kept = keptAgents(view)
  const picks = draft.agents.filter(r => r.agent)
  const stored = (id) => kept.find(a => a.agent === id)
  // A choice the server asks to confirm again can be saved as it is.
  const reconfirm = picks.some(r => stored(r.agent)?.reconfirm)
  // Every chosen agent's tools have to be read before a save.
  const loading = picks.some(r => !choices[r.agent])
  // An agent that cannot be read can only be saved as it was stored.
  const unreadable = picks.some(r => choices[r.agent]?.unavailable && !stored(r.agent))
  // The add-on may have been given several agents by a newer version of it.
  const severalAllowed = Boolean(view?.severalAgents)
  const tooMany = view && !severalAllowed && picks.length > 1
  const agentsChanged = picks.length !== kept.length || picks.some((r, i) => {
    const was = kept[i]
    if (r.agent !== was.agent) return true
    const stillThere = allowedTools(choices[r.agent]?.tools, was.agentTools)
    return !same(r.agentTools, stillThere) || (was.agentTools || []).length !== stillThere.length
  })
  // A choice saved before the page said that the add-on sees the tool names
  // can be saved as it is, which says yes to that.
  const namesHidden = asks.agent && kept.length > 0 && !view?.toolNamesShown
  const changed = view && (reconfirm || stale || namesHidden || draft.binding !== (view.binding || '') || draft.model !== (view.model || '') || agentsChanged || (picks.length > 0 && draft.toolCalls !== Boolean(view.toolCalls)) || draft.conversations !== Boolean(view.conversations) || draft.inbox !== Boolean(view.inbox))
  const modelChoices = draft.model && !models.includes(draft.model) ? [draft.model, ...models] : models
  const several = draft.agents.length > 1
  const canAdd = severalAllowed && picks.length === draft.agents.length && draft.agents.length < MAX_AGENTS && agents.length > draft.agents.length
  const save = () => run({
    op: 'set', addonId: app.id, binding: draft.binding, model: draft.model, showToolNames: true, toolCalls: asks.toolCalls && draft.toolCalls, conversations: asks.conversations && draft.conversations, inbox: asks.inbox && draft.inbox,
    agents: picks.map(r => ({ agent: r.agent, agentTools: r.agentTools, toolChoices: choices[r.agent]?.tools || [], toolActs: choices[r.agent]?.acts || [], unavailable: choices[r.agent]?.unavailable })),
  })

  return (
    <section className="ao-pane__section" aria-labelledby="ao-pane-delegation" data-testid="app-delegation">
      <h3 className="ao-section__title" id="ao-pane-delegation">{t('delegation.title')}</h3>
      <p className="ao-quiet ao-pane__text" data-testid="delegation-intro">{t(asks.agent ? 'delegation.introAgent' : 'delegation.intro')}</p>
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
        <>
          {draft.agents.map((r, i) => {
            const read = choices[r.agent]
            const was = stored(r.agent)
            const id = `${agentId}-${r.key}`
            const toolsChanged = was?.reconfirm ? (was.toolsChanged || []) : []
            return (
              <div className="ao-field" key={r.key} data-testid="delegation-agent-block">
                <label htmlFor={id}>{several ? t(asks.run ? 'delegation.agentNumbered' : 'delegation.agentToolsOfNumbered', { number: i + 1 }) : t(asks.run ? 'delegation.agent' : 'delegation.agentToolsOf')}</label>
                <select id={id} className="dk-select" value={r.agent} disabled={busy || !view} onChange={(e) => pickAgent(r.key, e.target.value)} data-testid="delegation-agent">
                  <option value="">{t('delegation.none')}</option>
                  {agents.filter(a => a.id === r.agent || !picks.some(p => p.agent === a.id)).map(a => <option key={a.id} value={a.id}>{a.name || a.id}</option>)}
                </select>
                {was?.reconfirm && (
                  <Callout tone="warn" className="ao-callout" testId="delegation-reconfirm">
                    <p>{t('delegation.reconfirm')}</p>
                    {toolsChanged.length > 0 && (
                      <p data-testid="delegation-tools-changed">
                        {t('delegation.toolsChanged')}{' '}
                        {toolsChanged.map((x, n) => <span key={x}>{n > 0 && ', '}<code>{x}</code></span>)}
                      </p>
                    )}
                  </Callout>
                )}
                {read?.unavailable && (
                  <Callout tone="warn" className="ao-callout" testId="delegation-agent-unavailable">
                    {t(was ? 'delegation.agentUnavailable' : 'delegation.agentUnreadable')}
                  </Callout>
                )}
                {r.agent && !read?.unavailable && (
                  <fieldset className="ao-field ao-tools" data-testid="delegation-agent-tools">
                    <legend>{t('delegation.agentTools')}</legend>
                    <p className="ao-quiet">{t('delegation.agentToolsNote')}</p>
                    {read && read.tools.length === 0 && <p className="ao-quiet">{t('delegation.noTools')}</p>}
                    {read?.tools.map(tool => (
                      <label key={tool.name}>
                        <input type="checkbox" className="dk-check" checked={r.agentTools.includes(tool.name)} disabled={busy} onChange={(e) => toggleTool(r.key, tool.name, e.target.checked)} data-testid={`delegation-tool-${tool.name}`} />
                        {' '}<code>{tool.name}</code>
                        {tool.writes && <span className="ao-tools__writes" data-testid={`delegation-tool-writes-${tool.name}`}>{t('delegation.toolWrites')}</span>}
                      </label>
                    ))}
                  </fieldset>
                )}
                {several && (
                  <div className="ao-pane__acts">
                    <Button variant="ghost" size="sm" disabled={busy} onClick={() => removeAgent(r.key)} data-testid="delegation-remove-agent">{t('delegation.removeAgent')}</Button>
                  </div>
                )}
              </div>
            )
          })}
          {view && agents.length === 0 && <p className="ao-quiet">{t('delegation.noAgents')}</p>}
          {view?.delegatedAgents?.some(a => a.agentGone) && <p className="ao-quiet" data-testid="delegation-agent-gone">{t('delegation.agentGone')}</p>}
          {tooMany && <Callout tone="warn" className="ao-callout" testId="delegation-one-agent">{t('delegation.oneAgentOnly')}</Callout>}
          {canAdd && (
            <div className="ao-pane__acts">
              <Button variant="secondary" size="sm" disabled={busy || !view} onClick={addAgent} data-testid="delegation-add-agent">{t('delegation.addAgent')}</Button>
            </div>
          )}
          {asks.run && <p className="ao-quiet">{t('delegation.agentNote')}</p>}
          {asks.toolCalls && (
            <div className="ao-field">
              <label>
                <input type="checkbox" className="dk-check" checked={draft.toolCalls} disabled={busy || !view || picks.length === 0} onChange={(e) => setDraft(d => ({ ...d, toolCalls: e.target.checked }))} data-testid="delegation-tool-calls" />
                {' '}{t('delegation.toolCalls')}
              </label>
              <p className="ao-quiet">{t('delegation.toolCallsNote')}</p>
            </div>
          )}
          {namesHidden && <p className="ao-quiet" data-testid="delegation-names-hidden">{t('delegation.namesHidden')}</p>}
        </>
      )}
      {asks.conversations && (
        <div className="ao-field">
          <label className="ao-tools__row">
            <input type="checkbox" className="dk-check" checked={draft.conversations} disabled={busy || !view} onChange={(e) => setDraft(d => ({ ...d, conversations: e.target.checked }))} data-testid="delegation-conversations" />
            {' '}{t('delegation.conversations')}
          </label>
          <p className="ao-quiet">{t('delegation.conversationsNote')}</p>
        </div>
      )}
      {asks.inbox && (
        <div className="ao-field">
          <label className="ao-tools__row">
            <input type="checkbox" className="dk-check" checked={draft.inbox} disabled={busy || !view} onChange={(e) => setDraft(d => ({ ...d, inbox: e.target.checked }))} data-testid="delegation-inbox" />
            {' '}{t('delegation.inbox')}
          </label>
          <p className="ao-quiet">{t('delegation.inboxNote')}</p>
        </div>
      )}
      {stale && <Callout tone="warn" role="alert" className="ao-callout" testId="delegation-stale">{t('delegation.stale')}</Callout>}
      {error && <Callout tone="error" role="alert" className="ao-callout" testId="delegation-error">{error}</Callout>}
      {saved && !error && !changed && <p className="ao-quiet" role="status" data-testid="delegation-saved">{t('delegation.saved')}</p>}
      <div className="ao-pane__acts">
        <Button size="sm" disabled={busy || loading || unreadable || tooMany || !changed} onClick={save} data-testid="delegation-save">{t('delegation.save')}</Button>
        {view?.delegation && <Button variant="ghost" size="sm" disabled={busy} onClick={() => run({ op: 'clear', addonId: app.id })} data-testid="delegation-stop">{t('delegation.stop')}</Button>}
      </div>
    </section>
  )
}
