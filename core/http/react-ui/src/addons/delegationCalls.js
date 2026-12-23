// The requests behind "Your setup" of an add-on's page: the
// connection, the model and the saved agents with their allowed tools that the
// person delegates to one add-on, for the delegated host operations
// (connector.notify, connector.actions, model.chat, agent.run, tool.call, conversation.post, inbox.post). A change carries the own-session confirmation header, which
// only a same-origin fetch of this page can set; a tool or an API key cannot.
//
// No React and no network: the node unit tests drive it directly.

const ADDON = /^[a-z][a-z0-9-]{0,63}$/
const MAX_TOOLS = 256
export const MAX_AGENTS = 16

const need = (ok, what) => { if (!ok) throw new TypeError(what) }
const name = (v) => v === undefined || v === null ? '' : String(v)

// agentChoice is what goes to the server for one agent: the ticked tools and
// what the person saw of them (the hash of each, and the grants of the agent).
// The server refuses the save when the agent changed since. An agent whose
// tools cannot be read (unavailable) goes with the tool names alone: the
// server keeps what it stored for them and adds nothing.
function agentChoice(call) {
  const agent = name(call.agent)
  need(agent.length <= 64, 'The choice is too long')
  const tools = Array.isArray(call.agentTools) ? call.agentTools.map(name) : []
  need(tools.length <= MAX_TOOLS && tools.every(x => x && x.length <= 128), 'The tools are not valid')
  need(agent || tools.length === 0, 'Tools are chosen for an agent')
  const agentTools = agent ? [...new Set(tools)].sort() : []
  const seen = toolOptions(call.toolChoices)
  const agentToolHashes = {}
  for (const n of call.unavailable ? [] : agentTools) {
    const hash = seen.find(t => t.name === n)?.hash || ''
    need(hash, 'A tool is chosen from the tools the agent has')
    agentToolHashes[n] = hash
  }
  const agentActs = agent && !call.unavailable && Array.isArray(call.toolActs) ? [...new Set(call.toolActs.map(name))].sort() : []
  // An agent given without roles keeps the stored ones; an empty list takes
  // them away, so a list that was given is sent as it is.
  const out = { agent, agentTools, agentToolHashes, agentActs }
  // toolMode says whether the runs follow the agent's tools. Left out, the
  // server keeps the stored mode and every unavailable tool.
  if (agent && call.toolMode) {
    out.toolMode = call.toolMode
    if (call.toolMode === 'inherit') out.excludedTools = [...new Set((call.excludedTools || []).map(name))].sort()
  }
  if (Array.isArray(call.roles)) out.roles = keys(call.roles, 'The roles are not valid')
  if (call.keepChanged) out.keepChanged = true
  return out
}

// keys reads a list of role or purpose IDs: each declared by the add-on, so
// of their shape, once.
const KEY = /^[a-z][a-z0-9-]{0,31}$/
export const MAX_CONNECTIONS = 8
function keys(list, what) {
  const out = Array.isArray(list) ? list.map(name) : []
  need(out.length <= 8 && out.every(k => KEY.test(k)), what)
  return [...new Set(out)]
}

// An omitted field preserves consent. Explicit false and [] revoke it.
function connectionsOf(list) {
  const out = (Array.isArray(list) ? list : []).map(c => {
    const row = { binding: name(c?.binding), purposes: keys(c?.purposes, 'The purposes are not valid') }
    if (c?.default !== undefined) {
      need(typeof c.default === 'boolean', 'The default must be a boolean')
      row.default = c.default
    }
    if (c?.channels !== undefined) {
      need(Array.isArray(c.channels) && c.channels.every(id => typeof id === 'string' && id), 'The channels are not valid')
      row.channels = [...new Set(c.channels)]
    }
    return row
  })
  need(out.length <= MAX_CONNECTIONS && out.every(c => c.binding && c.binding.length <= 128), 'The connections are not valid')
  need(new Set(out.map(c => c.binding)).size === out.length, 'A connection is chosen twice')
  return out
}

// delegationRequest validates one call and returns { path, method, headers,
// body }.
export function delegationRequest(call) {
  const { op, addonId } = call || {}
  need(typeof addonId === 'string' && ADDON.test(addonId), 'A delegation call needs an add-on')
  const path = `/api/addons/${encodeURIComponent(addonId)}/delegation`
  const json = { Accept: 'application/json' }
  const confirm = { ...json, 'Content-Type': 'application/json', 'X-LocalAI-Confirm': addonId }
  switch (op) {
    case 'get': {
      // agent asks for the tools of one of the person's agents; with, for the
      // tools it would have after suggested changes that are not saved.
      const agent = name(call.agent)
      need(agent.length <= 64, 'The choice is too long')
      const query = new URLSearchParams()
      if (agent) {
        query.set('agent', agent)
        for (const c of Array.isArray(call.with) ? call.with : []) {
          if (c?.op === 'addAddon') query.set('withAddon', 'true')
          else if (c?.op === 'addSkill') query.append('withSkill', name(c.value))
          else if (c?.op === 'grant') query.append('withGrant', name(c.value))
        }
      }
      // A space stays %20, as encodeURIComponent writes it.
      return { method: 'GET', path: agent ? `${path}?${query.toString().replace(/\+/g, '%20')}` : path, headers: json }
    }
    case 'set': {
      const binding = name(call.binding), model = name(call.model)
      need(binding.length <= 128 && model.length <= 255, 'The choice is too long')
      // agents is a list of { agent, agentTools, toolChoices, toolActs,
      // unavailable };
      // the same fields on the call itself mean one agent.
      const list = Array.isArray(call.agents) ? call.agents.filter(a => name(a?.agent)) : [call]
      need(list.length <= MAX_AGENTS, 'Too many agents')
      need(new Set(list.map(a => name(a.agent))).size === list.length, 'An agent is chosen twice')
      // One agent, or none, keeps the single-agent form of the request; roles
      // and keepChanged go only in the list form.
      const listOnly = list.some(a => name(a?.agent) && (Array.isArray(a.roles) || a.keepChanged))
      const body = list.length > 1 || listOnly
        ? { binding, model, delegatedAgents: list.map(agentChoice) }
        : { binding, model, ...agentChoice(list[0] || {}) }
      // Several connections, each with the purposes it carries: binding is
      // the first, for an older server.
      const connections = connectionsOf(call.connections)
      if (connections.length) {
        need(!binding || binding === connections[0].binding, 'The binding is the first connection')
        body.binding = connections[0].binding
        body.connections = connections
      }
      // The person agreed, on this page, that the add-on sees the names of
      // the tools they tick.
      const some = list.some(a => name(a.agent))
      if (call.showToolNames && some) body.showToolNames = true
      // The person lets the add-on run the ticked reading tools itself.
      if (call.toolCalls && some) body.toolCalls = true
      // The person lets the add-on write in the conversations where they use
      // it. It needs nothing else chosen.
      if (call.conversations) body.conversations = true
      // The person lets the add-on add notifications to their inbox.
      if (call.inbox) body.inbox = true
      return { method: 'PUT', path, headers: confirm, body }
    }
    case 'clear':
      return { method: 'DELETE', path, headers: confirm }
  }
  throw new TypeError('Unknown delegation operation')
}

// asksFor tells which choices an add-on asks for: a connection (to message the
// person and read the answers), a model and an agent. An agent is asked for to
// run it (run), to call its reading tools directly (toolCalls), or both.
// conversations asks to write back where the person used the add-on, and inbox
// to add notifications to their inbox. reminders says that the host reminds
// people of what the add-on reports, for which they choose the inbox and
// connections too. reminderInbox and reminderConnection mark a choice that is
// for those reminders only: the add-on asks for no operation that would use it
// (the server stores it apart).
export function asksFor(delegable, reminders = false) {
  const list = Array.isArray(delegable) ? delegable : []
  const sends = list.includes('connector.notify')
  const reminderConnection = Boolean(reminders) && !sends && !list.includes('connector.actions')
  const reminderInbox = Boolean(reminders) && !sends && !list.includes('inbox.post')
  return {
    ...(reminders ? { reminderConnection, reminderInbox } : {}),
    connection: sends || list.includes('connector.actions') || Boolean(reminders),
    model: list.includes('model.chat'),
    agent: list.includes('agent.run') || list.includes('tool.call'),
    run: list.includes('agent.run'),
    toolCalls: list.includes('tool.call'),
    conversations: list.includes('conversation.post'),
    // With connector.notify the inbox is offered as its backup (notifyInbox),
    // and the reminders use the same agreement.
    inbox: list.includes('inbox.post') || reminderInbox,
    // A message that no chosen connection can take may go to the inbox, when
    // the person agrees (the same agreement as inbox).
    notifyInbox: list.includes('connector.notify'),
  }
}

// toolOptions reads the tools of an agent that the server offers: each is
// { name, writes, private, hash } and what the server says of it for the
// person: title, description, source and sourceKind. writes marks a tool that
// may write, send or spend; a tool not known to only read counts as one.
// private marks one that reads the person's own files, documents or
// collections. defaultOn is the server's word that a first choice ticks the
// tool. hash digests the tool as the person sees it, and goes back
// with a save; nothing else of this does.
export function toolOptions(choices) {
  const out = []
  const seen = new Set()
  for (const c of Array.isArray(choices) ? choices : []) {
    // title, description and source are the words of whoever serves the
    // tool, shown as plain text; sourceKind is builtin, addon or mcp.
    const tool = typeof c === 'string'
      ? { name: c, writes: true, private: false, defaultOn: false, hash: '', title: c, description: '', source: '', sourceKind: '' }
      : { name: name(c?.name), writes: c?.writes !== false, private: c?.private === true, defaultOn: c?.defaultOn === true, hash: name(c?.hash), title: name(c?.title) || name(c?.name), description: name(c?.description), source: name(c?.source), sourceKind: ['builtin', 'addon', 'mcp'].includes(c?.sourceKind) ? c.sourceKind : '', ...(c?.unavailable === true ? { unavailable: true } : {}), ...(c?.standIn === true ? { standIn: true } : {}) }
    if (!tool.name || seen.has(tool.name)) continue
    seen.add(tool.name)
    out.push(tool)
  }
  return out.sort((a, b) => a.name.localeCompare(b.name))
}

// allowedTools keeps the allowed tools that the agent still has, sorted: a
// tool the agent lost cannot be allowed, and a tool it gained is off.
export function allowedTools(choices, allowed) {
  const have = new Set(toolOptions(choices).map(c => c.name))
  return [...new Set((Array.isArray(allowed) ? allowed : []).filter(x => have.has(x)))].sort()
}

// unchangedTools names the tools that are in both lists with the same hash:
// the tools that are still as the person saw them.
export function unchangedTools(before, after) {
  const was = new Map(toolOptions(before).map(t => [t.name, t.hash]))
  return new Set(toolOptions(after).filter(t => t.hash && was.get(t.name) === t.hash).map(t => t.name))
}

// defaultTools is what a newly picked agent starts with: the tools the server
// marks. The server decides (tools that only read, not of the person's own data
// and not of another add-on), so the page keeps no rule of its own.
export function defaultTools(choices) {
  return toolOptions(choices).filter(c => c.defaultOn).map(c => c.name)
}

// bindingNote says why a chosen connection cannot carry a message now, or ''.
export function bindingNote(binding) {
  if (!binding) return ''
  if (binding.unavailable) return 'unavailable'
  if (!binding.enabled) return 'off'
  if (!binding.notifyChat) return 'noChat'
  return ''
}

// The setup of an add-on with one of the person's agents
// (/api/addons/{id}/agent-setup). get reads the suggestion and where each
// agent stands; apply sends the changes the person ticked, with the revision
// of the agent they read, all or none. The undo of an apply is an apply.
const SETUP_OPS = ['addAddon', 'addSkill', 'appendInstructions', 'grant', 'removeAddon', 'removeSkill', 'removeInstructions', 'revoke']
export const MAX_SETUP_CHANGES = 32
export const MAX_SETUP_INSTRUCTIONS = 2000

export function agentSetupRequest(call) {
  const { op, addonId } = call || {}
  need(typeof addonId === 'string' && ADDON.test(addonId), 'An agent setup call needs an add-on')
  const path = `/api/addons/${encodeURIComponent(addonId)}/agent-setup`
  const json = { Accept: 'application/json' }
  switch (op) {
    case 'get':
      return { method: 'GET', path, headers: json }
    case 'apply': {
      const agent = name(call.agent), revision = name(call.revision)
      need(agent && agent.length <= 64 && revision && revision.length <= 64, 'An agent and its revision are required')
      const changes = (Array.isArray(call.changes) ? call.changes : []).map(c => ({ op: name(c?.op), value: name(c?.value) }))
      need(changes.length > 0 && changes.length <= MAX_SETUP_CHANGES, 'Give 1 to 32 changes')
      for (const c of changes) {
        need(SETUP_OPS.includes(c.op) && c.value, 'A change is not valid')
        need(c.value.length <= MAX_SETUP_INSTRUCTIONS, 'A change is too long')
      }
      return { method: 'POST', path, headers: { ...json, 'Content-Type': 'application/json', 'X-LocalAI-Confirm': addonId }, body: { agent, revision, changes } }
    }
  }
  throw new TypeError('Unknown agent setup operation')
}

// Whether an add-on asks a person for anything, so there is a setup to show.
export function asksForSomething(delegable, reminders = false) {
  const asks = asksFor(delegable, reminders)
  return Boolean(asks.connection || asks.model || asks.agent || asks.conversations || asks.inbox)
}
