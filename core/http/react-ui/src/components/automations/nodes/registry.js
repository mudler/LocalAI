// The kinds of step, in one explicit list: each folder is one kind, with its
// model (what it takes and gives, made from the catalog) and its panel.
// Nothing here names an add-on: tools, events and agents come from the
// catalog.
//
// What the editor needs to know about one kind lives in its model, so a new
// kind changes only its folder and the lists here and in panels.js. Besides
// kind, icon, label and ports(step, ctx), a model may give:
//   create(ctx, opts)      the config of a new step
//   available(ctx)         false greys the kind out in the Add step menu
//   title(step, ctx)       the name of a step with no title of its own
//   fixedTitle(ctx)        a name that replaces any title
//   fromTrigger(trigger)   the config of the step of a one-step trigger, or null
//   oneStep(step)          whether the trigger alone can hold the step
//   triggerTask(step)      what the trigger saves of it: { agentId, model, prompt }
//   triggerProblems(step)  what is wrong with it in a one-step automation;
//                          a blocking one stops the save
//   problems(step, ctx)    what is wrong with it in a workflow
//   fixedInputs(step)      the inputs that its config fills
//   dropsStaleLinks        an edit removes the lines into inputs it no longer takes
//   autoLinks              an edit joins its new inputs to the steps before it
//   readsOutside(step, ctx, outsideStart)  whether it may read what others write
//   acts(step, ctx)        the grants it needs
//   ownsAct(act)           the grants that go with the last step that needs them
//   keptActs(step, ctx, acts)  owned grants of acts to keep: the step cannot be
//                          judged, or the person gave them to it
//   clean(config)          the config as the server takes it
//   local, removable, eachable
import start from './start/model.js'
import agent from './agent/model.js'
import addon from './addon/model.js'
import paths from './paths/model.js'
import filter from './filter/model.js'
import extractor from './extractor/model.js'
import decision from './decision/model.js'
import send from './send/model.js'
import inbox from './inbox/model.js'
import remind from './remind/model.js'

export const KINDS = [start, agent, addon, paths, filter, extractor, decision, send, inbox, remind]

const byKind = new Map(KINDS.map((k) => [k.kind, k]))

/** The model of a kind; an unknown kind takes and gives nothing. */
export function kindOf(kind) {
  return byKind.get(kind) || { kind, icon: 'square-dashed', label: 'automations.kinds.unknown', ports: () => ({ takes: [], gives: [] }) }
}

/** The kinds a person adds from the Add step menu, in its order. */
export const ADDABLE = ['agent', 'extractor', 'decision', 'addon', 'paths', 'filter', 'send', 'inbox']

/**
 * What a step takes and gives. A step that asks first and sends a rejection
 * on also gives that output: the reason, as the server adds it.
 */
export function portsOf(step, ctx) {
  const p = kindOf(step.kind).ports(step, ctx)
  const out = step.ask?.on_reject_output
  if (!out || p.gives.some((f) => f.path === out)) return p
  return { ...p, gives: [...p.gives, { path: out, type: 'record', rejected: true }] }
}

/** The inputs of a step that its config fills. */
export function fixedInputs(step) {
  return kindOf(step.kind).fixedInputs?.(step) || []
}

/** Whether a grant follows the steps: some kind adds and removes it. */
export function followsSteps(act) {
  return KINDS.some((k) => k.ownsAct?.(act))
}
