// The rules of "Your setup" on an add-on's page: the draft a person edits, what
// it changes, what needs them, what an Undo may send back, and how the tools of
// an agent are grouped and searched. No React and no network: the node unit
// tests drive it directly.
//
// Consent rules held here:
//   - a newly picked agent starts with the tools the server marks (defaultTools);
//   - a bulk tick touches only the tools it is given, and only ticks a tool
//     that writes when the person ticked it or copied it from their own choice;
//   - Undo sends back exactly what the person had, or nothing at all;
//   - connections and roles are sent only as the person chose them.

import { channelChoices } from '../utils/channelChoices.js'
import { allowedTools, MAX_AGENTS, toolOptions } from './delegationCalls.js'

export const keptAgents = (view) => (view?.delegatedAgents || []).filter(a => !a.agentGone)

export const agentName = (view, id) => (view?.agents || []).find(a => a.id === id)?.name || id

export const bindingName = (binding) => (binding ? binding.name || binding.kind : '')

// The words of a role or a purpose, in the person's language when the add-on
// gives it. They are the add-on's own, shown as plain text.
export function keyWords(key, field, language = '') {
  const by = key?.[`${field}s`] || {}
  return by[language] || by[String(language).split('-')[0]] || key?.[field] || ''
}

// The add-on's word for its resources in the language of the page, else in
// English; lang then says so, for a screen reader. Null without a word.
export function resourceNoun(resource, language = '') {
  if (!resource?.noun) return null
  const primary = String(language).split('-')[0]
  const own = resource.nouns?.[language] || resource.nouns?.[primary]
  if (own?.noun) return { noun: own.noun, plural: own.nounPlural || own.noun }
  return { noun: resource.noun, plural: resource.nounPlural || resource.noun, lang: primary === 'en' ? undefined : 'en' }
}

export const hasDestinations = view => Boolean(view?.notificationDestinations && view.purposes?.length && view.asks?.includes('connector.notify'))

// The host already filtered this list by ownership, capability and approval.
export const destinationChoices = (binding, grant) => channelChoices(binding?.channels || [], grant.channels || [])

export function missingDefaults(view, connections) {
  if (!hasDestinations(view)) return []
  const active = connections.filter(c => {
    const b = view.bindings?.find(b => b.id === c.binding)
    return c.default && b?.enabled && !b.unavailable && b.notifyChat
  })
  return view.purposes.filter(p => !active.some(c => c.every || c.purposes.includes(p.id)))
}

// A choice that makes its connection one the add-on sends to by default: the
// add-on sends messages, the choice is not set aside for explicit ones and it
// takes something.
const defaultChoice = (view, c) => Boolean(view?.asks?.includes('connector.notify')
  && c.default !== false && (!view.purposes?.length || c.every || c.purposes.length))

// Whether a message with no destination of its own can go to it now.
export function sendsByDefault(view, c) {
  const b = view?.bindings?.find(x => x.id === c.binding)
  return defaultChoice(view, c) && Boolean(b?.enabled && !b.unavailable && b.notifyChat)
}

// The connections that the draft makes a default, or a default for more than
// before: chats that get messages on Save which they do not get now.
export function newDefaults(view, connections) {
  const stored = storedConnections(view)
  return connections.filter(c => {
    if (!sendsByDefault(view, c)) return false
    const old = stored.find(o => o.binding === c.binding)
    return !old || !defaultChoice(view, old) || (!old.every && Boolean(c.every || c.purposes.some(p => !old.purposes.includes(p))))
  })
}

export function destinationFields(view, grant) {
  if (!hasDestinations(view)) return {}
  return { default: grant?.default === true, channels: [...(grant?.channels || [])] }
}

// The connections of what the server holds, the first one first. A stored
// connection without purposes takes every one (`every`), unless the add-on
// dropped all those it had (retired): then it takes nothing. In a draft, a
// connection with neither is one the person still has to say the use of.
export function storedConnections(view) {
  const list = Array.isArray(view?.connections) && view.connections.length
    ? view.connections
    : view?.binding ? [{ binding: view.binding, purposes: [] }] : []
  return list.map(c => ({
    ...destinationFields(view, { ...c, default: c.default ?? true }),
    binding: c.binding, purposes: [...(c.purposes || [])], ...(!c.purposes?.length && !c.retired ? { every: true } : {}),
  }))
}

const purposeKey = c => c.every ? '*' : [...(c.purposes || [])].sort().join(',')
const destinationKey = c => JSON.stringify([c.default, [...(c.channels || [])].sort()])
const connectionKey = c => JSON.stringify([c.binding, purposeKey(c), destinationKey(c)])
export const sameConnections = (a, b) => a.length === b.length && a.every((c, i) => connectionKey(c) === connectionKey(b[i]))

// Whether the runs of a draft row, or of a stored agent, follow the agent.
const inherits = (row) => row?.toolMode === 'inherit'

// The names of the tools a run has: the ticked ones, or for a row that follows
// the agent every tool of it but the ones switched off.
export function runTools(read, row) {
  if (!inherits(row)) return row.agentTools
  const off = new Set(row.excluded || row.excludedTools || [])
  return toolOptions(read?.tools).filter(t => !t.standIn && !off.has(t.name)).map(t => t.name)
}

// The tools that the runs gain when a ticked list is changed for "follow the
// agent": shown before the person saves.
export function addedBySwitch(read, row) {
  return toolOptions(read?.tools).filter(t => !t.standIn && !t.unavailable && !row.agentTools.includes(t.name) && !(row.excluded || []).includes(t.name)).map(t => t.name)
}

// What was switched off before stays off.
export const followAgent = () => ({ toolMode: 'inherit' })

// Switches tools of a row that follows the agent off or on. agentTools, which
// is what tool.call may run, loses a tool that goes off and gets it back only
// when it was in the stored list (`listed`), so a switch never widens it.
export function switchTools(read, row, names, on, listed = []) {
  const stored = new Set(listed)
  return {
    excluded: tick(row.excluded || [], names, !on),
    agentTools: tick(row.agentTools, on ? names.filter(n => stored.has(n)) : names, on),
  }
}

// The draft of what the server holds: one row per kept agent with its tools
// and roles. For an add-on that declares roles, an agent that holds none is one
// of its "other" agents (extra), and stays chosen when a role it is given later
// is taken away.
export function draftOf(view, choices) {
  const declared = (view?.roles || []).length > 0
  return {
    connections: storedConnections(view),
    model: view?.model || '',
    agents: keptAgents(view).map(a => ({
      agent: a.agent, agentTools: allowedTools(choices?.[a.agent]?.tools, a.agentTools), roles: [...(a.roles || [])],
      ...(view?.inheritTools ? { toolMode: a.toolMode || 'list', excluded: [...(a.excludedTools || [])] } : {}),
      ...(declared && !a.roles?.length ? { extra: true } : {}),
    })),
    toolCalls: Boolean(view?.toolCalls),
    conversations: Boolean(view?.conversations),
    inbox: Boolean(view?.inbox),
  }
}

// What the draft changes against what is stored, one entry for each thing a
// person would call a change.
export function draftChanges(view, draft, choices) {
  if (!view) return []
  const out = []
  const was = draftOf(view, choices)
  for (const row of draft.agents.filter(r => r.agent)) {
    const old = was.agents.find(a => a.agent === row.agent)
    const roles = row.roles || []
    for (const role of roles.filter(r => !old?.roles.includes(r))) out.push({ kind: 'roleGiven', agent: row.agent, role })
    // A new agent with a role is one change, which its role says.
    if (!old) { if (!roles.length) out.push({ kind: 'agentAdded', agent: row.agent }); continue }
    for (const role of old.roles.filter(r => !roles.includes(r))) out.push({ kind: 'roleTaken', agent: row.agent, role })
    const stored = keptAgents(view).find(a => a.agent === row.agent)
    if (inherits(row) !== inherits(old)) out.push({ kind: inherits(row) ? 'followsAgent' : 'followsList', agent: row.agent })
    // A row that follows the agent changes by what is switched off.
    const off = row.excluded || []
    const wasOff = old.excluded || []
    const more = inherits(row)
      ? wasOff.filter(n => !off.includes(n)).length
      : row.agentTools.filter(n => !old.agentTools.includes(n)).length
    // A tool the agent lost counts: saving takes it out of the choice.
    const fewer = inherits(row)
      ? off.filter(n => !wasOff.includes(n)).length
      : (stored.agentTools || []).filter(n => !row.agentTools.includes(n)).length
    if (more) out.push({ kind: 'toolsMore', agent: row.agent, count: more })
    if (fewer) out.push({ kind: 'toolsFewer', agent: row.agent, count: fewer })
  }
  for (const old of was.agents) {
    if (!draft.agents.some(r => r.agent === old.agent)) out.push({ kind: 'agentRemoved', agent: old.agent })
  }
  for (const c of draft.connections) {
    const old = was.connections.find(x => x.binding === c.binding)
    if (!old) out.push({ kind: 'binding', value: c.binding, purposes: c.purposes })
    else if (purposeKey(old) !== purposeKey(c)) out.push({ kind: 'purposes', value: c.binding, purposes: c.purposes, every: Boolean(c.every) })
    if (hasDestinations(view) && (!old || destinationKey(old) !== destinationKey(c))) {
      out.push({ kind: 'destinations', value: c.binding, ...destinationFields(view, c) })
    }
  }
  for (const old of was.connections) {
    if (!draft.connections.some(c => c.binding === old.binding)) out.push({ kind: 'noBinding', value: old.binding })
  }
  if (draft.model !== was.model) out.push({ kind: 'model', value: draft.model })
  const some = draft.agents.some(r => r.agent)
  if (some && draft.toolCalls !== was.toolCalls) out.push({ kind: 'toolCalls', on: draft.toolCalls })
  if (draft.conversations !== was.conversations) out.push({ kind: 'conversations', on: draft.conversations })
  if (draft.inbox !== was.inbox) out.push({ kind: 'inbox', on: draft.inbox })
  return out
}

// What a save says about the connections. Unchanged ones are left out, so the
// server keeps them exactly as stored. Changed ones are named in full: for an
// add-on with purposes each carries some, and one that carried every purpose
// carries each of the declared ones.
export function connectionsCall(view, connections) {
  const binding = connections[0]?.binding || ''
  const declared = (view?.purposes || []).map(p => p.id)
  if (!declared.length || !connections.length || sameConnections(connections, storedConnections(view))) return { binding }
  return { binding, connections: connections.map(c => ({ binding: c.binding, purposes: c.every ? declared : c.purposes, ...destinationFields(view, c) })) }
}

// The agents whose review a save must leave waiting: they have something to
// confirm (stored, or named by `refused` after a refused save) and the person
// did not open their tools (reviewed). A save with no edit and no tools opened
// is the confirmation of all that is shown, except of the agents `held`: an
// earlier save left them waiting, so only opening their tools settles them.
export function unreviewedAgents(view, changes, { reviewed, held, refused = [] }) {
  const all = changes.length > 0 || reviewed.size > 0
  const asked = [...keptAgents(view).filter(a => a.reconfirm).map(a => a.agent), ...refused]
  return new Set(asked.filter(id => !reviewed.has(id) && (all || held.has(id))))
}

// draftCall is the delegation call of a draft. The hashes and grants are those
// of `choices`: what the person saw. The agents of `keep` stay as they wait.
export function draftCall(addonId, view, draft, choices, asks, keep = new Set()) {
  // A row that follows the agent lists a changed tool again when the person
  // saves what they saw: it is on.
  const listed = (r) => {
    if (!inherits(r) || keep.has(r.agent)) return r.agentTools
    const changed = keptAgents(view).find(a => a.agent === r.agent)?.toolsChanged || []
    return tick(r.agentTools, changed.filter(n => !(r.excluded || []).includes(n)), true)
  }
  // Without a mode the server keeps every unavailable tool, so a save that
  // may take one away names the mode.
  const mode = (r) => r.toolMode || (choices[r.agent]?.tools?.some(t => t.unavailable) ? 'list' : undefined)
  const roles = (view?.roles || []).length > 0
  return {
    op: 'set', addonId, ...connectionsCall(view, draft.connections), model: draft.model, showToolNames: true,
    toolCalls: asks.toolCalls && draft.toolCalls, conversations: asks.conversations && draft.conversations,
    inbox: Boolean((asks.inbox || asks.notifyInbox) && draft.inbox),
    agents: draft.agents.filter(r => r.agent).map(r => ({
      agent: r.agent, agentTools: listed(r), ...(mode(r) ? { toolMode: mode(r), excludedTools: r.excluded || [] } : {}), toolChoices: choices[r.agent]?.tools || [], toolActs: choices[r.agent]?.acts || [], unavailable: choices[r.agent]?.unavailable,
      ...(roles ? { roles: r.roles || [] } : {}),
      ...(keep.has(r.agent) ? { keepChanged: true } : {}),
    })),
  }
}

// Whether a connection of the draft still lacks what it is for.
export const lacksPurpose = (view, connections) => Boolean(view?.purposes?.length) && connections.some(c => !c.every && !c.purposes.length)

// Takes a role from a row. A row left with no role goes, unless the person
// chose it as an other agent: it is then an other agent again.
const without = (row, role) => {
  const roles = (row.roles || []).filter(x => x !== role)
  return roles.length || row.extra ? [{ ...row, roles }] : []
}

// A role is on one agent at most: giving it to `agent` takes it from the
// others.
export function assignRole(rows, role, agent, makeRow) {
  const out = []
  let found = false
  for (const r of rows) {
    if (r.agent === agent) {
      found = true
      out.push({ ...r, roles: [...new Set([...(r.roles || []), role])] })
    } else if ((r.roles || []).includes(role)) {
      out.push(...without(r, role))
    } else {
      out.push(r)
    }
  }
  if (!found && agent) out.push({ ...makeRow(agent), roles: [role] })
  return out
}

export const takeRole = (rows, key, role) => rows.flatMap(r => (r.key === key ? without(r, role) : [r]))

// Whether the person can allow one more agent that holds no role: an add-on
// that declares roles and may use several agents, with an agent left to choose
// and no choice still open.
export function canAddOther(view, rows) {
  const chosen = rows.filter(r => r.agent).length
  return (view?.roles || []).length > 0 && Boolean(view.severalAgents)
    && !rows.some(r => r.extra && !r.agent)
    && chosen < MAX_AGENTS && (view.agents || []).length > chosen
}

// Adds the choice of an other agent. The empty row that stands in while nothing
// is chosen has no place beside it.
export const addOtherAgent = (rows, makeRow) => [...rows.filter(r => r.agent), { ...makeRow(), extra: true }]

// The declared roles that no agent of the rows has.
export const emptyRoles = (declared, rows) => (declared || []).filter(role => !rows.some(r => r.agent && (r.roles || []).includes(role.id)))

// The person chose the inbox or a connection for reminders only and the add-on
// now asks to use it itself.
export const remindersOnly = (view) => Boolean(view?.inboxRemindersOnly || view?.connectionsRemindersOnly)

// A stored choice that a save without edits confirms: an agent changed since,
// the add-on was never told the names of the ticked tools, or part of it is for
// reminders only (remindersOnly).
export function needsConfirm(view, asks, keep = new Set()) {
  const kept = keptAgents(view)
  return remindersOnly(view) || kept.some(a => a.reconfirm && !keep.has(a.agent)) || Boolean(asks.agent && kept.length > 0 && !view?.toolNamesShown)
}

// The add-on's own tools are named addon__<id>__<tool>.
const ADDON_TOOL = /^addon__([a-z][a-z0-9-]{0,63}?)__(.+)$/

export function addonTool(name) {
  const m = ADDON_TOOL.exec(String(name || ''))
  return m ? { addon: m[1], tool: m[2] } : null
}

// The unattended grant a run needs for an add-on's action, when the agent
// does not hold it: its runs stop at the first such tool.
export function missingAddonGrant(ticked, tools, acts) {
  const held = new Set(acts || [])
  if (held.has('act.addons')) return false
  return toolOptions(tools).some(t => {
    const own = addonTool(t.name)
    return own && t.writes && ticked.includes(t.name) && !held.has(`act.addons:${own.addon}`)
  })
}

// What needs the person, from what is stored (not from the draft). Each entry
// has one thing they can do about it.
export function attentionItems(view, choices, asks) {
  if (!view) return []
  const out = []
  const kept = keptAgents(view)
  for (const a of kept) {
    const changed = a.toolsChanged || []
    if (a.reconfirm && changed.length) out.push({ kind: 'toolsChanged', agent: a.agent, tools: changed })
    else if (a.reconfirm) out.push({ kind: 'reconfirm', agent: a.agent })
    const read = choices?.[a.agent]
    if (read?.unavailable) out.push({ kind: 'unreadable', agent: a.agent })
    else if (read && asks.run && missingAddonGrant(runTools(read, { ...a, agentTools: a.agentTools || [] }), read.tools, read.acts)) out.push({ kind: 'noGrant', agent: a.agent })
  }
  if ((view.delegatedAgents || []).some(a => a.agentGone)) out.push({ kind: 'agentGone' })
  if (view.delegation && kept.length) {
    for (const role of emptyRoles(view.roles, kept).filter(r => r.required)) out.push({ kind: 'roleEmpty', role: role.id })
  }
  if (asks.agent && !view.severalAgents && kept.length > 1) out.push({ kind: 'oneAgent' })
  for (const c of storedConnections(view)) {
    const b = (view.bindings || []).find(x => x.id === c.binding)
    if (!b) out.push({ kind: 'bindingGone', id: c.binding })
    else if (b.unavailable) out.push({ kind: 'bindingUnavailable', name: bindingName(b), id: c.binding })
    else if (!b.enabled) out.push({ kind: 'bindingOff', name: bindingName(b), id: c.binding })
    else if (!b.notifyChat && c.default !== false) out.push({ kind: 'bindingNoChat', name: bindingName(b), id: c.binding })
    if (b && !b.unavailable && destinationChoices(b, c).some(x => x.unavailable)) out.push({ kind: 'channelGone', name: bindingName(b), id: c.binding })
    if (b && view.purposes?.length && !c.every && !c.purposes.length) out.push({ kind: 'bindingRetired', name: bindingName(b), id: c.binding })
  }
  return out
}

export function setupStatus(view, items) {
  if (!view?.delegation) return 'unset'
  return items.length ? 'attention' : 'ready'
}

// What two reads must agree on for them to be the same choice.
export function choiceSignature(view) {
  return JSON.stringify([
    view?.delegation || '', view?.binding || '', view?.model || '', Boolean(view?.toolCalls), Boolean(view?.conversations), Boolean(view?.inbox), Boolean(view?.toolNamesShown),
    (view?.delegatedAgents || []).map(a => [a.agent, [...(a.agentTools || [])].sort(), [...(a.roles || [])].sort(), a.toolMode || '', [...(a.excludedTools || [])].sort()]),
    storedConnections(view).map(connectionKey),
  ])
}

// What the person chose, whatever an agent did since: a ticked tool that
// changed is still ticked. A save compares it with what its page showed, so a
// choice narrowed in another window is not put back by this one.
export function chosenSignature(view) {
  return choiceSignature({
    ...view,
    delegatedAgents: (view?.delegatedAgents || []).map(a => ({ ...a, agentTools: [...new Set([...(a.agentTools || []), ...(a.toolsChanged || [])])] })),
  })
}

// Taking the delegation back removes its places. An undo does not do that to
// places added since.
export const undoAllowed = (call, now) => !(call?.op === 'clear' && now?.places?.length)

// undoCall is the delegation call that puts back what the person had before a
// save, or null when that cannot be done exactly. It never allows more than
// they had: a choice that waited for a confirmation was narrower than the
// agent is now, and the server cannot be told the narrower one. The hashes and
// grants are the ones read before the save, so the server refuses the Undo if
// an agent changed since.
export function undoCall(addonId, before, choices, after = null) {
  if (!before) return null
  if (!before.delegation) return after?.places?.length ? null : { op: 'clear', addonId }
  // A save cannot store a choice as one for reminders only again: sending it
  // back would let the add-on use it.
  if (remindersOnly(before)) return null
  const kept = keptAgents(before)
  if (kept.some(a => a.reconfirm || a.toolsUnavailable || !choices?.[a.agent] || choices[a.agent].unavailable)) return null
  if (kept.length > 1 && !before.severalAgents) return null
  // The server keeps the stored connections of a save that leaves them out, so
  // connections that the save changed are named. A connection that carried
  // every purpose cannot be named as such: no exact way back.
  const was = storedConnections(before)
  const declared = (before.purposes || []).length > 0
  const changed = declared && was.length > 0 && (!after || !sameConnections(was, storedConnections(after)))
  if (changed && was.some(c => !c.purposes.length)) return null
  const roles = (before.roles || []).length > 0
  return {
    op: 'set', addonId, binding: was[0]?.binding || '', ...(changed ? { connections: was.map(c => ({ binding: c.binding, purposes: c.purposes, ...destinationFields(before, c) })) } : {}), model: before.model || '',
    showToolNames: Boolean(before.toolNamesShown), toolCalls: Boolean(before.toolCalls), conversations: Boolean(before.conversations), inbox: Boolean(before.inbox),
    agents: kept.map(a => ({
      agent: a.agent, agentTools: allowedTools(choices[a.agent].tools, a.agentTools), toolChoices: choices[a.agent].tools, toolActs: choices[a.agent].acts,
      ...(before.inheritTools ? { toolMode: a.toolMode || 'list', excludedTools: a.excludedTools || [] } : {}),
      ...(roles ? { roles: a.roles || [] } : {}),
    })),
  }
}

const KIND_ORDER = { addon: 0, builtin: 2, mcp: 3, other: 4 }

// How one tool is shown. Without the server's details the title is the name,
// and only the add-on prefix tells where it comes from.
export function toolFacts(tool, { addonId = '', addonTitle = '' } = {}) {
  const own = addonTool(tool.name)
  const kind = tool.sourceKind in KIND_ORDER ? tool.sourceKind : own ? 'addon' : 'other'
  const mine = Boolean(own && own.addon === addonId)
  const source = tool.source || (mine ? addonTitle : own ? own.addon : '')
  const short = own ? own.tool : tool.name
  return {
    name: tool.name,
    // toolOptions puts the name where the server gave no title.
    title: tool.title && tool.title !== tool.name ? tool.title : short,
    short,
    description: tool.description || '',
    writes: tool.writes !== false,
    // It reads the person's own files, documents or collections.
    private: tool.private === true,
    kind,
    source,
    mine,
    group: `${kind}:${source}`,
  }
}

export const TOOL_FILTERS = ['all', 'read', 'write']

export function filterTools(facts, query = '', filter = 'all') {
  const q = String(query).trim().toLowerCase()
  return facts.filter(f => (filter === 'all' || (filter === 'write') === f.writes)
    && (!q || [f.title, f.name, f.description, f.source].some(x => x.toLowerCase().includes(q))))
}

// The tools in groups by source: the add-on's own first, then other add-ons,
// the built-in groups and the MCP servers.
export function groupTools(facts) {
  const groups = new Map()
  for (const f of facts) {
    if (!groups.has(f.group)) groups.set(f.group, { id: f.group, kind: f.kind, source: f.source, mine: f.mine, tools: [] })
    groups.get(f.group).tools.push(f)
  }
  const rank = (g) => (g.mine ? -1 : KIND_ORDER[g.kind])
  const list = [...groups.values()].sort((a, b) => rank(a) - rank(b) || a.source.localeCompare(b.source))
  for (const g of list) g.tools.sort((a, b) => a.title.localeCompare(b.title) || a.name.localeCompare(b.name))
  return list
}

export const tick = (ticked, names, on) => {
  const set = new Set(ticked)
  for (const n of names) if (on) set.add(n)
  else set.delete(n)
  return [...set].sort()
}

// The ticks of another of the person's agents, kept to the tools that are the
// very same one on this agent (same server and definition).
export function copiedTicks(from, to) {
  const hashes = new Map(toolOptions(to).map(t => [t.name, t.hash]))
  return toolOptions(from.tools)
    .filter(t => from.ticked.includes(t.name) && t.hash && hashes.get(t.name) === t.hash)
    .map(t => t.name)
}

export function tickCounts(facts, ticked) {
  const on = facts.filter(f => ticked.includes(f.name))
  return { total: facts.length, ticked: on.length, read: on.filter(f => !f.writes).length, write: on.filter(f => f.writes).length, reads: facts.filter(f => !f.writes).length, writes: facts.filter(f => f.writes).length }
}
