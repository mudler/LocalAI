// The requests behind the "Your choices" section of an add-on's details: the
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
  return { agent, agentTools, agentToolHashes, agentActs }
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
      // agent asks for the tools of one of the person's agents.
      const agent = name(call.agent)
      need(agent.length <= 64, 'The choice is too long')
      return { method: 'GET', path: agent ? `${path}?agent=${encodeURIComponent(agent)}` : path, headers: json }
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
      // One agent, or none, keeps the single-agent form of the request.
      const body = list.length > 1
        ? { binding, model, delegatedAgents: list.map(agentChoice) }
        : { binding, model, ...agentChoice(list[0] || {}) }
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
// to add notifications to their inbox.
export function asksFor(delegable) {
  const list = Array.isArray(delegable) ? delegable : []
  return {
    connection: list.includes('connector.notify') || list.includes('connector.actions'),
    model: list.includes('model.chat'),
    agent: list.includes('agent.run') || list.includes('tool.call'),
    run: list.includes('agent.run'),
    toolCalls: list.includes('tool.call'),
    conversations: list.includes('conversation.post'),
    inbox: list.includes('inbox.post'),
  }
}

// toolOptions reads the tools of an agent that the server offers: each is
// { name, writes, hash }. writes marks a tool that may write, send or spend;
// a tool not known to only read counts as one. hash digests the tool as the
// person sees it, and goes back with a save.
export function toolOptions(choices) {
  const out = []
  const seen = new Set()
  for (const c of Array.isArray(choices) ? choices : []) {
    const tool = typeof c === 'string' ? { name: c, writes: true, hash: '' } : { name: name(c?.name), writes: c?.writes !== false, hash: name(c?.hash) }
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

// defaultTools is what a newly picked agent starts with: the tools that only
// read. A tool that may write, send or spend stays off until the person
// ticks it.
export function defaultTools(choices) {
  return toolOptions(choices).filter(c => !c.writes).map(c => c.name)
}

// bindingNote says why a chosen connection cannot carry a message now, or ''.
export function bindingNote(binding) {
  if (!binding) return ''
  if (!binding.enabled) return 'off'
  if (!binding.notifyChat) return 'noChat'
  return ''
}
