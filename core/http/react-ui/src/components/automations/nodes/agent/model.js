import { placeholderInputs } from '../placeholders.js'
import { SEND_ACT, ownsSendAct } from '../sendAct.js'
import { readsOutside as toolReadsOutside } from '../addon/model.js'

// An agent step: one of the owner's saved agents. What it takes and gives is
// declared on the agent (the catalog), plus a text input for each {name} of
// its extra instructions.
export const agentOf = (step, ctx) => (ctx.catalog?.agents || []).find((a) => a.id === step.config?.agent)

/** The grant that lets an agent act through one of its add-ons. */
export const addonAct = (addon) => `act.addons:${addon}`

// The add-on grants of acts that an agent step keeps: those of the agent's
// own add-ons, which the person gave on the step. With such a grant the
// agent may act through the add-on; with the step's approval on, each call
// that acts waits for a person. An agent the catalog does not list keeps every add-on grant: the
// editor cannot tell which add-ons it uses.
function keptActs(step, ctx, acts) {
  const a = agentOf(step, ctx)
  const addon = (x) => x.startsWith('act.addons:')
  if (!a) return step.config?.agent ? acts.filter(addon) : []
  const mine = new Set((a.addons || []).map(addonAct))
  return acts.filter((x) => mine.has(x))
}

// Whether an agent step may read what other people write: the start does
// (outsideStart), or a tool of one of the agent's add-ons returns such text
// by its declared effects (a read tool that declares none counts).
function readsOutside(step, ctx, outsideStart) {
  if (outsideStart) return true
  const a = agentOf(step, ctx)
  const addons = new Set((ctx.catalog?.actions || []).filter(toolReadsOutside).map((x) => x.addon))
  return (a?.addons || []).some((x) => addons.has(x))
}

export default {
  kind: 'agent',
  icon: 'robot',
  label: 'automations.kinds.agent',
  create: (ctx, opts = {}) => ({ config: { agent: opts.agent || ctx.catalog?.agents?.[0]?.id || '', instructions: '' } }),
  title: (step, ctx) => agentOf(step, ctx)?.name || '',
  ports: (step, ctx) => {
    const a = agentOf(step, ctx)
    const takes = [...(a?.takes || [])]
    return { takes: [...takes, ...placeholderInputs(takes, step.config?.instructions)], gives: a ? a.gives : [] }
  },
  available: (ctx) => !!(ctx.catalog?.agents || []).length,
  fromTrigger: (trigger) => (trigger.watch ? null : { agent: trigger.agent_id || '', instructions: trigger.prompt || '', model: trigger.model || '' }),
  oneStep: (step) => !(step.config?.send || step.each || step.ask),
  triggerTask: (step) => ({ agentId: step.config?.agent, model: step.config?.model || '', prompt: (step.config?.instructions || '').trim() }),
  triggerProblems: (step) => ((step.config?.instructions || '').trim() ? [] : [{ code: 'local.no_prompt', blocking: true }]),
  problems: (step, ctx) => {
    if (!step.config?.agent) return [{ code: 'local.no_agent' }]
    return agentOf(step, ctx) ? [] : [{ code: 'local.agent_gone' }]
  },
  readsOutside,
  keptActs,
  // A step with send writes to the owner's approved channels.
  acts: (step) => (step.config?.send ? [SEND_ACT] : []),
  ownsAct: ownsSendAct,
  // An agent step of a workflow runs a saved agent: the model of a one-step
  // trigger stays with the trigger.
  clean: (config) => {
    const rest = { ...config }
    delete rest.model
    return rest
  },
  eachable: true,
}
