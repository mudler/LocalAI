// The rules of the setup panel ("Set up <add-on> with an agent"): its steps,
// what starts ticked, the changes it sends to the agent, the draft of the
// delegation, and what an Undo may send. No React and no network: the node
// unit tests drive it directly.
//
// Consent rules held here:
//   - only the person's ticks become changes; nothing comes from the add-on's
//     page, and the add-on's suggestion never ticks an act grant, a tool that
//     writes, reads the person's own data or is another add-on's, or "run
//     tools by itself";
//   - the text added to the instructions is the text on screen;
//   - Undo only takes away from the agent, and puts back the earlier
//     delegation exactly or leaves it alone.

import { allowedTools, defaultTools, unchangedTools } from './delegationCalls.js'
import { assignRole, draftOf, keptAgents } from './delegationModel.js'

export const STEPS = ['agent', 'changes', 'tools', 'reach', 'review']

// The steps that have something to ask. `setup` is the suggestion of the
// add-on for agents, or null when it has none.
export function stepsFor(asks, setup) {
  return STEPS.filter(step => (
    step === 'agent' || step === 'tools' ? asks.agent
      : step === 'changes' ? asks.agent && Boolean(setup)
        : step === 'reach' ? asks.connection || asks.model || asks.conversations || asks.inbox || asks.notifyInbox || asks.toolCalls
          : true))
}

const byLanguage = (text, by, language) => by?.[language] || by?.[String(language).split('-')[0]] || text || ''

// What the add-on suggests for one agent, against what the agent has.
export function changeOptions(setup, agent, language = '') {
  const suggestion = setup?.suggestion
  const has = agent?.has || {}
  return {
    // An agent that may already act on its own gains the actions of the
    // add-on with it.
    addon: { has: Boolean(has.addon), widens: !has.addon && (has.acts || []).includes('act.addons') },
    skills: (suggestion?.skills || []).map(name => ({ name, has: (has.skills || []).includes(name) })),
    instructions: suggestion?.instructions
      ? { has: Boolean(has.instructions), text: byLanguage(suggestion.instructions, suggestion.instructionsByLanguage, language).trim(), max: suggestion.maxInstructions || 2000 }
      : null,
    acts: (suggestion?.acts || []).map(a => ({ grant: a.grant, reason: byLanguage(a.reason, a.reasons, language), has: (has.acts || []).includes(a.grant) })),
  }
}

// What starts ticked: the add-on, its skills and its text, which the person
// reads. No act grant, and nothing that widens. An agent that already works for
// the add-on (`kept`) is not offered the text again by itself: it may hold the
// person's own wording of it.
export function initialTicks(options, kept = false) {
  return {
    addon: !options.addon.has && !options.addon.widens,
    skills: options.skills.filter(s => !s.has).map(s => s.name),
    instructions: Boolean(options.instructions && !options.instructions.has && !kept),
    acts: [],
  }
}

// The changes to send for the ticks, those the agent does not have yet. `text`
// is what the person sees in the box.
export function agentChanges(addonId, options, ticks, text) {
  const out = []
  if (ticks.addon && !options.addon.has) out.push({ op: 'addAddon', value: addonId })
  for (const s of options.skills) if (!s.has && ticks.skills.includes(s.name)) out.push({ op: 'addSkill', value: s.name })
  const added = String(text || '').trim()
  if (options.instructions && !options.instructions.has && ticks.instructions && added) out.push({ op: 'appendInstructions', value: added })
  for (const a of options.acts) if (!a.has && ticks.acts.includes(a.grant)) out.push({ op: 'grant', value: a.grant })
  return out
}

// The changes that alter which tools or grants the agent has: what the tool
// list is read with.
export const previewChanges = (changes) => changes.filter(c => c.op !== 'appendInstructions')

// The act grants that an apply of `changes` adds.
export const grantsOf = (changes) => changes.filter(c => c.op === 'grant').map(c => c.value)

// The ticks of the tool step after the list was read again. A tick stays on a
// tool that is the same as before. A tool seen for the first time starts as
// for a new choice (defaultTools). For an agent that already works for the add-on, the stored ticks
// are the start and nothing new is ticked.
export function toolTicks({ before, ticked, after, stored, seen }) {
  if (!before) return stored ? allowedTools(after, stored.agentTools) : defaultTools(after)
  const same = unchangedTools(before, after)
  const fresh = stored ? [] : defaultTools(after).filter(n => !seen.includes(n))
  return allowedTools(after, [...ticked.filter(n => same.has(n)), ...fresh])
}

// The draft of the delegation after the panel: the stored choice with the
// chosen agent (and role), its ticked tools, and the choices of the reach
// step. `dropped` are the agents that stop working for the add-on.
export function panelDraft(view, choices, { agent, role, tools, toolMode, excluded, connections, model, inbox, conversations, toolCalls }) {
  const draft = draftOf(view, choices)
  let rows = draft.agents
  if (agent) {
    const mine = { agent, agentTools: tools, roles: rows.find(r => r.agent === agent)?.roles || [], ...(toolMode ? { toolMode, excluded: excluded || [] } : {}) }
    rows = rows.some(r => r.agent === agent) ? rows.map(r => (r.agent === agent ? mine : r)) : [...rows, mine]
    if (role) rows = assignRole(rows, role, agent, () => mine)
    // An add-on of an earlier level works with one agent.
    if (!view.severalAgents) rows = rows.filter(r => r.agent === agent)
  }
  return {
    draft: { connections, model, agents: rows, toolCalls: Boolean(toolCalls && rows.length), conversations, inbox },
    dropped: keptAgents(view).map(a => a.agent).filter(id => !rows.some(r => r.agent === id)),
  }
}

// The other agents whose changes a save would confirm: the server keeps the
// grants an agent holds when the person saves, so they must see this first.
export const confirmsOthers = (view, draft, agent) => keptAgents(view)
  .filter(a => a.agent !== agent && a.reconfirm && draft.agents.some(r => r.agent === a.agent))
  .map(a => a.agent)

// What changed in an agent between two reads of the setup, for the person
// whose apply was refused.
export function agentDifference(was, now) {
  if (!now) return [{ kind: 'gone' }]
  const out = []
  const a = was?.has || {}
  const b = now.has || {}
  if (Boolean(a.addon) !== Boolean(b.addon)) out.push({ kind: b.addon ? 'addonAdded' : 'addonRemoved' })
  for (const s of b.skills || []) if (!(a.skills || []).includes(s)) out.push({ kind: 'skillAdded', value: s })
  for (const s of a.skills || []) if (!(b.skills || []).includes(s)) out.push({ kind: 'skillRemoved', value: s })
  for (const g of b.acts || []) if (!(a.acts || []).includes(g)) out.push({ kind: 'actAdded', value: g })
  for (const g of a.acts || []) if (!(b.acts || []).includes(g)) out.push({ kind: 'actRemoved', value: g })
  if (Boolean(a.instructions) !== Boolean(b.instructions)) out.push({ kind: b.instructions ? 'textAdded' : 'textRemoved' })
  return out.length ? out : [{ kind: 'other' }]
}

const NARROWING = ['removeAddon', 'removeSkill', 'removeInstructions', 'revoke']

// The undo of an apply, as sent: only the changes that take away, whatever the
// answer held.
export function undoChanges(result) {
  return (result?.undo?.changes || []).filter(c => NARROWING.includes(c.op))
}
