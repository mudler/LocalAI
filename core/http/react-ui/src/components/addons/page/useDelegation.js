import { useCallback, useEffect, useRef, useState } from 'react'
import { apiUrl } from '../../../utils/basePath'
import { modelsApi } from '../../../utils/api'
import { emitSetupChanged } from '../../../addons/setupEvents'
import { allowedTools, asksFor, defaultTools, delegationRequest, toolOptions, unchangedTools } from '../../../addons/delegationCalls'
import { addOtherAgent, agentName, assignRole, choiceSignature, chosenSignature, draftCall, draftChanges, draftOf, keptAgents, lacksPurpose, needsConfirm, takeRole as withoutRole, undoAllowed, undoCall, unreviewedAgents } from '../../../addons/delegationModel'

export async function sendDelegation(call) {
  const r = delegationRequest(call)
  const res = await fetch(apiUrl(r.path), {
    method: r.method, headers: r.headers, credentials: 'same-origin',
    ...(r.body ? { body: JSON.stringify(r.body) } : {}),
  })
  let data = null
  try { data = await res.json() } catch { data = null }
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

// The tools and the grants of one agent.
export const toolsOf = (v) => ({ tools: toolOptions(v?.toolChoices), acts: v?.toolActs || [], unavailable: Boolean(v?.toolChoicesUnavailable) })

// The tools of a stored agent that cannot be read: the allowed names, which a
// save sends back as they are.
const keptAsStored = (a) => ({ tools: toolOptions(a.agentTools), acts: [], unavailable: true })

let lastKey = 0
const row = (agent = '', agentTools = [], roles = [], extra = false) => ({ key: ++lastKey, agent, agentTools, roles, ...(extra ? { extra } : {}) })
// There is always at least one row, empty while no agent is chosen.
const withRows = (draft) => ({ ...draft, agents: draft.agents.length ? draft.agents.map(a => ({ ...row(a.agent, a.agentTools, a.roles, a.extra), ...(a.toolMode ? { toolMode: a.toolMode, excluded: a.excluded } : {}) })) : [row()] })

const EMPTY = { connections: [], model: '', agents: [], toolCalls: false, conversations: false, inbox: false }

// What one person chose for one add-on, and the draft they edit. The server
// keeps the choice per person and checks it at every call of the add-on. Every
// write goes through delegationRequest, which carries the own-session
// confirmation. The page holds this, so the draft stays while they move
// between its tabs.
export function useDelegation(app, { onSaved, onUndone, revision = 0 } = {}) {
  const addonId = app?.id || ''
  const asks = asksFor(app?.delegable, app?.reminders)
  const anyAsk = asks.connection || asks.model || asks.agent || asks.conversations || asks.inbox
  const [view, setView] = useState(null)
  const [status, setStatus] = useState('loading')
  const [loadError, setLoadError] = useState(null)
  const [reading, setReading] = useState('')
  const [models, setModels] = useState([])
  const [draft, setDraft] = useState(() => withRows(EMPTY))
  const [choices, setChoices] = useState({})
  // The tools that changed under a save the server refused, by agent. Set
  // while the person has to look at them again.
  const [stale, setStale] = useState(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)
  const [attempt, setAttempt] = useState(0)
  // The agent picked last in each row: a slow read for an earlier pick is
  // dropped.
  const picked = useRef({})
  // Counts the writes. An Undo belongs to one of them and dies with the next.
  const writes = useRef(0)
  // The agents whose tools the person opened since the draft was taken, and
  // those that an earlier save of this page left waiting.
  const [reviewed, setReviewed] = useState(() => new Set())
  const [held, setHeld] = useState(() => new Set())
  const markReviewed = useCallback((agent) => { setReviewed(s => (s.has(agent) ? s : new Set(s).add(agent))) }, [])
  const callbacks = useRef({})
  callbacks.current = { onSaved, onUndone }

  // take shows what the server holds. Nothing changes until the tools of
  // every chosen agent are read, so a save never drops ticks that had not
  // arrived yet.
  const take = useCallback(async (v) => {
    const known = {}
    await Promise.all(keptAgents(v).map(async (a) => {
      // One agent that cannot be read must not take the page, and with it the
      // other agents and Stop, away.
      let read = null
      if (!a.toolsUnavailable) {
        setReading(agentName(v, a.agent))
        try {
          read = toolsOf(a.agent === v.agent ? v : await sendDelegation({ op: 'get', addonId, agent: a.agent }))
        } catch {
          read = null
        }
      }
      known[a.agent] = read && !read.unavailable ? read : keptAsStored(a)
    }))
    setReviewed(new Set())
    setView(v)
    setChoices(known)
    setDraft(withRows(draftOf(v, known)))
    setStatus('ready')
    return known
  }, [addonId])

  useEffect(() => {
    if (!anyAsk || !addonId) return undefined
    let live = true
    setStatus('loading'); setLoadError(null); setError(null); setStale(null); setView(null); setHeld(new Set())
    sendDelegation({ op: 'get', addonId })
      .then(v => (live ? take(v) : null))
      .catch((e) => { if (live) { setLoadError(e); setStatus('error') } })
    if (asks.model) {
      modelsApi.listV1()
        .then(r => { if (live) setModels((r?.data || []).map(m => m.id).filter(Boolean)) })
        .catch(() => { if (live) setModels([]) })
    }
    return () => { live = false }
    // revision counts the saves made outside this page, by the setup panel.
  }, [addonId, anyAsk, asks.model, take, attempt, revision])

  const edit = (change) => { setError(null); setDraft(d => ({ ...d, ...change })) }
  const setRow = (key, change) => setDraft(d => ({ ...d, agents: d.agents.map(r => r.key === key ? { ...r, ...change(r) } : r) }))

  const pickAgent = async (key, agent) => {
    picked.current[key] = agent
    // The role stays with the card: it is the part, not the agent, that the
    // person is filling.
    // A new choice follows the agent when the add-on takes that.
    setRow(key, () => ({ agent, agentTools: [], toolMode: view.inheritTools ? 'inherit' : undefined, excluded: [] }))
    setStale(null)
    setError(null)
    if (!agent) return
    // An agent that is stored comes back as stored, not with new defaults.
    const stored = keptAgents(view).find(a => a.agent === agent)
    if (stored && choices[agent]) {
      setRow(key, () => ({ agentTools: allowedTools(choices[agent].tools, stored.agentTools), ...(view.inheritTools ? { toolMode: stored.toolMode || 'list', excluded: stored.excludedTools || [] } : {}) }))
      return
    }
    setChoices(c => { const next = { ...c }; delete next[agent]; return next })
    try {
      const read = toolsOf(await sendDelegation({ op: 'get', addonId, agent }))
      if (picked.current[key] !== agent) return
      setChoices(c => ({ ...c, [agent]: read }))
      // The server says which tools start on.
      setRow(key, r => r.agent === agent ? { agentTools: defaultTools(read.tools) } : {})
    } catch (e) {
      setError({ kind: 'load', message: e.message })
    }
  }
  const setTools = (key, patch) => { setError(null); setRow(key, () => patch) }
  const addAgent = () => setDraft(d => ({ ...d, agents: [...d.agents, row()] }))
  const addOther = () => { const made = row(); setDraft(d => ({ ...d, agents: addOtherAgent(d.agents, () => made) })) }
  // Gives a role to an agent, adding the agent when it is not chosen yet.
  const giveRole = (role, agent) => {
    if (!agent) return
    setError(null)
    const present = draft.agents.some(r => r.agent === agent)
    const made = row(agent)
    setDraft(d => ({ ...d, agents: assignRole(d.agents.filter(r => r.agent), role, agent, () => made) }))
    if (!present) pickAgent(made.key, agent)
  }
  // Takes a role away. An agent that was there for that role only goes too.
  const takeRole = (key, role) => setDraft(d => {
    const agents = withoutRole(d.agents, key, role)
    return { ...d, agents: agents.length ? agents : [row()] }
  })
  const removeAgent = (key) => setDraft(d => {
    const agents = d.agents.filter(r => r.key !== key)
    return { ...d, agents: agents.length ? agents : [row()] }
  })
  const discard = () => { setReviewed(new Set()); setError(null); setStale(null); setDraft(withRows(draftOf(view, choices))) }

  const fail = (e) => setError(e.status === 403 ? { kind: 'ownSession' } : { kind: 'save', message: e.message })

  const picks = draft.agents.filter(r => r.agent)
  const refused = Object.entries(stale || {}).filter(([, tools]) => tools.length).map(([agent]) => agent)
  // What a save now would leave waiting.
  const keep = view ? unreviewedAgents(view, draftChanges(view, draft, choices), { reviewed, held, refused }) : new Set()

  const save = async () => {
    const changes = draftChanges(view, draft, choices)
    const call = draftCall(addonId, view, draft, choices, asks, keep)
    const names = view
    setBusy(true); setError(null); setStale(null)
    const mine = ++writes.current
    try {
      // What the person has right now, which another window may have changed:
      // an Undo goes back to this and to nothing older.
      let before = null
      try { before = await sendDelegation({ op: 'get', addonId }) } catch { before = null }
      // Changed elsewhere since this page read it: this draft is not saved over
      // it. The page shows what is there now.
      if (before && chosenSignature(before) !== chosenSignature(names)) {
        await take(before)
        setError({ kind: 'elsewhere' })
        return
      }
      const after = await sendDelegation(call)
      const undo = before ? undoCall(addonId, before, choices, after) : null
      setHeld(keep)
      await take(after)
      const signature = choiceSignature(after)
      callbacks.current.onSaved?.({ changes, view: names, undo: undo ? () => runUndo(mine, signature, undo) : null })
    } catch (e) {
      if (e.type === 'choice_changed' && call.agents.length) await rereadAgents(call.agents)
      else fail(e)
    } finally {
      setBusy(false)
    }
  }

  // The server does not say which agent changed: read them all again. A tick
  // stays only on a tool that is the same as the person saw it; a changed tool
  // is off until they tick it again. Nothing is saved until they save again.
  const rereadAgents = async (agents) => {
    const changed = {}
    setStale(changed)
    try {
      await Promise.all(agents.map(async (a) => {
        const read = toolsOf(await sendDelegation({ op: 'get', addonId, agent: a.agent }))
        if (read.unavailable) return
        const unchanged = unchangedTools(a.toolChoices, read.tools)
        const lost = a.agentTools.filter(n => !unchanged.has(n))
        setStale(s => ({ ...s, [a.agent]: lost }))
        setChoices(c => ({ ...c, [a.agent]: read }))
        setDraft(d => ({ ...d, agents: d.agents.map(r => r.agent === a.agent
          ? { ...r, agentTools: allowedTools(read.tools, r.agentTools).filter(n => unchanged.has(n)) }
          : r) }))
      }))
    } catch (e) {
      setError({ kind: 'load', message: e.message })
    }
  }

  const runUndo = async (mine, signature, call) => {
    if (writes.current !== mine) { setError({ kind: 'undoGone' }); return }
    setBusy(true); setError(null)
    try {
      const now = await sendDelegation({ op: 'get', addonId })
      if (choiceSignature(now) !== signature || !undoAllowed(call, now)) { setError({ kind: 'undoGone' }); return }
      writes.current += 1
      await take(await sendDelegation(call))
      callbacks.current.onUndone?.()
    } catch (e) {
      if (e.type === 'choice_changed') setError({ kind: 'undoGone' })
      else fail(e)
    } finally {
      setBusy(false)
    }
  }

  const stop = async () => {
    setBusy(true); setError(null); setStale(null)
    writes.current += 1
    try {
      await take(await sendDelegation({ op: 'clear', addonId }))
    } catch (e) {
      fail(e)
    } finally {
      setBusy(false)
    }
  }

  const kept = keptAgents(view)
  const stored = (id) => kept.find(a => a.agent === id)
  // The add-on may have been given several agents by a newer version of it.
  const severalAllowed = Boolean(view?.severalAgents)
  const tooMany = Boolean(view) && !severalAllowed && picks.length > 1
  // Every chosen agent's tools have to be read before a save, and an agent
  // that cannot be read can only be saved as it was stored.
  const blocked = picks.some(r => !choices[r.agent] || (choices[r.agent].unavailable && !stored(r.agent))) || tooMany || lacksPurpose(view, draft.connections)
  const changes = draftChanges(view, draft, choices)
  const confirm = Boolean(view) && (needsConfirm(view, asks, keep) || stale !== null)

  // A first place makes the delegation: the page's copy learns its ID, so a
  // later save does not take it for a change made elsewhere.
  const noteDelegation = useCallback((id) => {
    if (id) setView(v => (v && !v.delegation ? { ...v, delegation: id } : v))
  }, [])

  // A saved channel was removed at once: the page and the draft lose it too.
  const dropChannel = useCallback((binding, channel) => {
    const without = (list) => (list || []).map(c => (c.binding === binding ? { ...c, channels: (c.channels || []).filter(x => x !== channel) } : c))
    setView(v => v && { ...v, connections: without(v.connections) })
    setDraft(d => ({ ...d, connections: without(d.connections) }))
  }, [])

  return {
    dropChannel, noteDelegation, addonId, asks, anyAsk, view, status, loadError, reading, models, draft, choices, stale, busy, error,
    retry: () => setAttempt(n => n + 1),
    edit, pickAgent, setTools, markReviewed, addAgent, addOther, removeAgent, giveRole, takeRole, discard, save, stop,
    stored, picks, severalAllowed, tooMany, blocked, changes, confirm, keep,
    dirty: changes.length > 0,
  }
}
