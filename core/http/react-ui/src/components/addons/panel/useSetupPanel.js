import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { apiUrl } from '../../../utils/basePath'
import { chatAgentsApi, modelsApi } from '../../../utils/api'
import { agentSetupRequest, asksFor, unchangedTools } from '../../../addons/delegationCalls'
import { agentName, choiceSignature, chosenSignature, draftCall, draftChanges, draftOf, keptAgents, lacksPurpose, needsConfirm, undoAllowed, undoCall } from '../../../addons/delegationModel'
import { agentChanges, agentDifference, changeOptions, confirmsOthers, initialTicks, panelDraft, previewChanges, stepsFor, toolTicks, undoChanges } from '../../../addons/setupFlow'
import { emitSetupChanged } from '../../../addons/setupEvents'
import { isSharedWithMe } from '../../../utils/agentShare'
import { sendDelegation, toolsOf } from '../page/useDelegation'

// The agent-setup routes. A write carries the same own-session confirmation as
// a delegation.
async function sendSetup(call) {
  const r = agentSetupRequest(call)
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
  if (r.method !== 'GET') emitSetupChanged(call.addonId)
  return data
}

const keptAsStored = (a) => ({ tools: toolsOf({ toolChoices: a.agentTools }).tools, acts: [], unavailable: true })

const reachOf = (view) => {
  const draft = draftOf(view, {})
  return { connections: draft.connections, model: draft.model, inbox: draft.inbox, conversations: draft.conversations, toolCalls: draft.toolCalls }
}

// The state of the setup panel. Everything the person ticks stays here until
// they press Apply; the add-on that asked for the panel has no way into it.
export function useSetupPanel(app, { role: askedRole = '', language, onApplied } = {}) {
  const addonId = app.id
  const asks = asksFor(app.delegable, app.reminders)
  const declared = Boolean(app.delegationSetup)
  const [data, setData] = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [attempt, setAttempt] = useState(0)
  const [step, setStep] = useState('')
  const [role, setRole] = useState('')
  const [agent, setAgent] = useState('')
  // The ticks and the text of the changes, by agent, so that going back and
  // choosing another agent loses nothing.
  const [edits, setEdits] = useState({})
  const [tools, setTools] = useState(null)
  const [reach, setReach] = useState(null)
  const [confirmed, setConfirmed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState(null)
  const [done, setDone] = useState(null)
  const [undone, setUndone] = useState(null)
  // What each agent was given and not yet taken back, also by an apply whose
  // save failed: one Undo covers them all.
  const given = useRef({})
  const live = useRef(true)
  useEffect(() => { live.current = true; return () => { live.current = false } }, [])

  // read takes everything from the server again: the stored choice, the
  // tools of the agents that already work for the add-on, the setup of each
  // agent and the agents shared with the person.
  const read = useCallback(async () => {
    const view = await sendDelegation({ op: 'get', addonId })
    const choices = {}
    await Promise.all(keptAgents(view).map(async (a) => {
      let got = null
      if (!a.toolsUnavailable) {
        try { got = toolsOf(a.agent === view.agent ? view : await sendDelegation({ op: 'get', addonId, agent: a.agent })) } catch { got = null }
      }
      choices[a.agent] = got && !got.unavailable ? got : keptAsStored(a)
    }))
    let setup = null
    if (declared && asks.agent) {
      try { setup = await sendSetup({ op: 'get', addonId }) } catch (e) { if (e.status !== 404) throw e }
    }
    let shared = []
    let own = {}
    if (asks.agent) {
      try {
        const all = (await chatAgentsApi.list())?.agents || []
        shared = all.filter(isSharedWithMe)
        own = Object.fromEntries(all.filter(a => !isSharedWithMe(a)).map(a => [a.id, a]))
      } catch { /* the list of own agents stands without them */ }
    }
    return { view, choices, setup, shared, own }
  }, [addonId, declared, asks.agent])

  useEffect(() => {
    let current = true
    setData(null); setLoadError(null)
    read().then(next => {
      if (!current) return
      const roles = next.view.roles || []
      const kept = keptAgents(next.view)
      const wanted = roles.find(r => r.id === askedRole)
        || roles.find(r => r.required && !kept.some(a => (a.roles || []).includes(r.id)))
        || roles.find(r => !kept.some(a => (a.roles || []).includes(r.id)))
        || roles[0]
      setRole(wanted?.id || '')
      // The agent that has the role, or the one that already works for the
      // add-on. Otherwise the person picks.
      setAgent(roles.length ? kept.find(a => (a.roles || []).includes(wanted.id))?.agent || '' : kept[0]?.agent || '')
      setReach(reachOf(next.view))
      setStep(stepsFor(asks, next.setup)[0])
      setData(next)
    }).catch(e => { if (current) setLoadError(e) })
    return () => { current = false }
    // The asked role only seeds the first choice.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [read, attempt])

  const [models, setModels] = useState([])
  useEffect(() => {
    let current = true
    modelsApi.listV1()
      .then(r => { if (current) setModels((r?.data || []).map(m => m.id).filter(Boolean)) })
      .catch(() => { if (current) setModels([]) })
    return () => { current = false }
  }, [])

  const view = data?.view || null
  const steps = view ? stepsFor(asks, data.setup) : []
  // The agents the person can choose: their own.
  const agents = useMemo(() => (data?.setup?.agents || (data?.view?.agents || []).map(a => ({ id: a.id, name: a.name }))), [data])
  const state = agents.find(a => a.id === agent) || null
  const stored = view ? keptAgents(view).find(a => a.agent === agent) || null : null
  const options = useMemo(() => (data?.setup && state ? changeOptions(data.setup, state, language) : null), [data, state, language])
  const edit = (agent && edits[agent]) || null
  const ticks = options ? edit?.ticks || initialTicks(options, Boolean(stored)) : null
  const text = options?.instructions ? edit?.text ?? options.instructions.text : ''
  const changes = options ? agentChanges(addonId, options, ticks, text) : []
  const setTicks = (patch) => { setProblem(null); setEdits(e => ({ ...e, [agent]: { text: e[agent]?.text, ticks: { ...ticks, ...patch } } })) }
  const setText = (value) => { setProblem(null); setEdits(e => ({ ...e, [agent]: { ticks, text: value } })) }

  // The tools of the chosen agent as it will be: read again when a ticked
  // change adds or takes a tool or a grant.
  const preview = JSON.stringify(previewChanges(changes))
  const wantTools = Boolean(view && agent && asks.agent && state)
  const [toolsAttempt, setToolsAttempt] = useState(0)
  useEffect(() => {
    if (!wantTools) return undefined
    let current = true
    const withChanges = JSON.parse(preview)
    setTools(t => (t && t.agent === agent ? { ...t, loading: true, error: '' } : { agent, loading: true, error: '' }))
    sendDelegation({ op: 'get', addonId, agent, ...(withChanges.length ? { with: withChanges } : {}) })
      .then(v => {
        if (!current) return
        const got = toolsOf(v)
        setTools(t => {
          // A list that could not be read is no earlier choice.
          const was = t && t.agent === agent && t.read && !t.read.unavailable ? t : null
          const ticked = got.unavailable ? [] : toolTicks({ before: was?.read.tools, ticked: was?.ticked || [], after: got.tools, stored, seen: was?.seen || [] })
          // A ticked tool that is no longer the same is off, and marked.
          const same = was ? unchangedTools(was.read.tools, got.tools) : null
          const changed = was ? was.ticked.filter(n => !same.has(n)) : stored?.toolsChanged || []
          // A new choice follows the agent when the add-on takes that; a
          // stored one stays as it is until the person switches.
          const kept = was ? { toolMode: t.toolMode, excluded: t.excluded }
            : view.inheritTools ? { toolMode: stored ? stored.toolMode || 'list' : 'inherit', excluded: stored?.excludedTools || [] } : {}
          return { agent, read: got, ticked, ...kept, changed, seen: [...new Set([...(was?.seen || []), ...got.tools.map(x => x.name)])], loading: false, error: '' }
        })
      })
      .catch(e => { if (current) setTools({ agent, loading: false, error: e.message }) })
    return () => { current = false }
    // `stored` follows `data`, which wantTools and toolsAttempt cover.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [addonId, agent, preview, wantTools, toolsAttempt])
  const toolsReady = Boolean(tools && tools.agent === agent && tools.read && !tools.loading && !tools.error && !tools.read.unavailable)

  const planned = view && reach && (!asks.agent || toolsReady)
    ? panelDraft(view, data.choices, { agent: asks.agent ? agent : '', role, tools: tools?.ticked || [], toolMode: tools?.toolMode, excluded: tools?.excluded, ...reach })
    : null
  const choices = planned && asks.agent ? { ...data.choices, [agent]: tools.read } : data?.choices || {}
  const delegationChanges = planned ? draftChanges(view, planned.draft, data.choices) : []
  const others = planned ? confirmsOthers(view, planned.draft, agent) : []
  const count = changes.length + delegationChanges.length
  const confirmOnly = Boolean(view && planned && count === 0 && (needsConfirm(view, asks) || stored?.reconfirm))
  const missingPurpose = lacksPurpose(view, reach?.connections || [])
  const canApply = Boolean(planned) && !busy && (count > 0 || confirmOnly) && !missingPurpose
    && (others.length === 0 || confirmed) && (!asks.agent || Boolean(agent)) && !tools?.loading

  const choose = (next) => { setProblem(null); setConfirmed(false); setAgent(next) }
  const chooseRole = (next) => {
    setProblem(null); setConfirmed(false); setRole(next)
    const holder = keptAgents(view).find(a => (a.roles || []).includes(next))
    if (holder) setAgent(holder.agent)
  }

  // A new agent starts with nothing: what it gets is ticked in the next step.
  const create = async (name, model) => {
    setBusy(true); setProblem(null)
    try {
      const made = await chatAgentsApi.create({ name, model })
      const next = await read()
      setData(next)
      setAgent(made?.id || made?.agent?.id || '')
      return true
    } catch (e) {
      setProblem({ kind: 'create', message: e.message })
      return false
    } finally {
      setBusy(false)
    }
  }

  const apply = async () => {
    if (!canApply) return
    setBusy(true); setProblem(null)
    const before = view
    const beforeChoices = data.choices
    const call = asks.agent || planned ? draftCall(addonId, view, planned.draft, choices, asks) : null
    let result = null
    try {
      // The stored choice must still be the one the person looked at: another
      // window may have changed it.
      const now = await sendDelegation({ op: 'get', addonId })
      if (chosenSignature(now) !== chosenSignature(before)) {
        const next = await read()
        // The ticks start again from what is stored now, so that nothing the
        // person narrowed elsewhere comes back by itself.
        setData(next); setReach(reachOf(next.view)); setTools(null); setToolsAttempt(n => n + 1); setConfirmed(false)
        setProblem({ kind: 'setupChanged' })
        return
      }
      if (changes.length) {
        try {
          result = await sendSetup({ op: 'apply', addonId, agent, revision: state.revision, changes })
        } catch (e) {
          // Nothing was applied. The draft stays; the agent is read again.
          const next = await read()
          setData(next); setToolsAttempt(n => n + 1); setConfirmed(false)
          if (e.type === 'agent_changed') {
            setProblem({ kind: 'agentChanged', agent, difference: agentDifference(state, next.setup?.agents.find(a => a.id === agent)) })
            setStep(steps.includes('changes') ? 'changes' : 'agent')
          } else {
            setProblem({ kind: e.status === 403 ? 'ownSession' : 'apply', message: e.message })
          }
          return
        }
      }
      if (result) {
        const had = given.current[agent]?.changes || []
        const applied = given.current[agent]?.applied || []
        given.current[agent] = { name: state.name, revision: result.undo.revision, changes: [...had, ...undoChanges(result)], applied: [...applied, ...result.applied] }
      }
      const undoes = { ...given.current }
      const applied = Object.values(undoes).flatMap(g => g.applied)
      let after
      try {
        after = await sendDelegation(call)
      } catch (e) {
        // Say what was applied before anything else can fail.
        if (applied.length) {
          setDone({ partial: true, message: e.message, stale: e.type === 'choice_changed', name: Object.values(undoes).map(g => g.name).join(', '), applied, undoes })
          onApplied?.()
        } else if (e.type === 'choice_changed') {
          setProblem({ kind: 'toolsChanged' }); setStep(steps.includes('tools') ? 'tools' : 'review')
        } else {
          setProblem({ kind: e.status === 403 ? 'ownSession' : 'save', message: e.message })
        }
        setConfirmed(false)
        try {
          const next = await read()
          if (live.current) { setData(next); setToolsAttempt(n => n + 1) }
        } catch { /* what the panel shows stands; Review again reads anew */ }
        return
      }
      setUndone(null)
      setDone({
        partial: false, agent, name: agent ? state?.name || agentName(after, agent) : '', role, count: Math.max(applied.length + delegationChanges.length, 1),
        applied, undoes, before, beforeChoices, after, signature: choiceSignature(after),
      })
      onApplied?.()
    } catch (e) {
      setProblem({ kind: 'save', message: e.message })
    } finally {
      if (live.current) setBusy(false)
    }
  }

  // Undo takes back from the agents what was added, then puts the earlier
  // choice back, exactly or not at all. It never allows more than the person
  // had before Apply.
  const undo = async () => {
    setBusy(true); setProblem(null)
    const left = []
    try {
      // Whether the setup is still the one Apply saved is asked before the
      // agents are touched: taking a tool from an agent changes how it reads.
      let restore = !done.partial
      let now = null
      if (restore) {
        try {
          now = await sendDelegation({ op: 'get', addonId })
          if (choiceSignature(now) !== done.signature) { restore = false; left.push('setupChanged') }
        } catch {
          restore = false; left.push('setup')
        }
      }
      for (const [id, g] of Object.entries(done.undoes)) {
        if (!g.changes.length) continue
        try {
          await sendSetup({ op: 'apply', addonId, agent: id, revision: g.revision, changes: g.changes })
          delete given.current[id]
        } catch (e) {
          left.push(e.type === 'agent_changed' ? 'agentChanged' : 'agent')
        }
      }
      if (restore) {
        try {
          const call = undoCall(addonId, done.before, done.beforeChoices, done.after)
          if (!call || !undoAllowed(call, now)) left.push('setup')
          else await sendDelegation(call)
        } catch {
          left.push('setup')
        }
      }
      setUndone({ left: [...new Set(left)] })
      onApplied?.()
    } finally {
      if (live.current) setBusy(false)
    }
  }

  const stop = async () => {
    setBusy(true); setProblem(null)
    try {
      await sendDelegation({ op: 'clear', addonId })
      setUndone(u => ({ left: (u?.left || []).filter(x => x !== 'setup' && x !== 'setupChanged'), stopped: true }))
      onApplied?.()
    } catch (e) {
      setProblem({ kind: 'save', message: e.message })
    } finally {
      if (live.current) setBusy(false)
    }
  }

  // After a setup, the next role starts over from what is stored. Without a
  // role (a save that did not go through) the person's choices stay.
  const again = (nextRole = '') => {
    setDone(null); setUndone(null); setProblem(null); setConfirmed(false)
    const next = nextRole && (view?.roles || []).some(r => r.id === nextRole)
    if (next) {
      given.current = {}
      setRole(nextRole); setAgent(''); setEdits({}); setTools(null)
      setStep(steps[0])
    } else {
      setStep('review')
    }
    read().then(fresh => {
      if (!live.current) return
      setData(fresh)
      if (next) setReach(reachOf(fresh.view))
      setToolsAttempt(n => n + 1)
    }).catch(e => setLoadError(e))
  }

  // Reads the connections again, for one made in another tab. The choices stay.
  const reloadConnections = async () => {
    try {
      const now = await sendDelegation({ op: 'get', addonId })
      if (live.current) setData(d => ({ ...d, view: { ...d.view, bindings: now.bindings } }))
    } catch (e) {
      setProblem({ kind: 'save', message: e.message })
    }
  }

  // A first place makes the delegation: the page's copy learns its ID, so a
  // later save does not take it for a change made elsewhere.
  // A saved channel was removed at once: the panel's read and ticks lose it too.
  const dropChannel = useCallback((binding, channel) => {
    const without = (list) => (list || []).map(c => (c.binding === binding ? { ...c, channels: (c.channels || []).filter(x => x !== channel) } : c))
    setData(d => d && { ...d, view: { ...d.view, connections: without(d.view.connections) } })
    setReach(r => r && { ...r, connections: without(r.connections) })
  }, [])

  const noteDelegation = useCallback((id) => {
    if (id) setData(d => (d && !d.view.delegation ? { ...d, view: { ...d.view, delegation: id } } : d))
  }, [])

  return {
    noteDelegation, dropChannel, addonId, asks, view, data, loadError, retry: () => setAttempt(n => n + 1), models,
    steps, step, setStep, role, chooseRole, agent, choose, create, agents, state, stored,
    options, ticks, text, setTicks, setText, changes,
    tools, toolsReady,
    toolRow: tools ? { toolMode: tools.toolMode, agentTools: tools.ticked || [], excluded: tools.excluded || [] } : null,
    setTools: (patch) => { setProblem(null); setTools(t => ({ ...t, ...patch, ...(patch.agentTools ? { ticked: patch.agentTools } : {}) })) }, retryTools: () => setToolsAttempt(n => n + 1),
    reach, setReach: (patch) => { setProblem(null); setReach(r => ({ ...r, ...patch })) },
    planned, delegationChanges, others, confirmed, setConfirmed, count, confirmOnly, missingPurpose, canApply,
    busy, problem, done, undone, apply, undo, stop, again, reloadConnections,
  }
}
