import { placeholderInputs } from '../placeholders.js'

// An add-on step: one tool of an installed add-on, called as the owner,
// outside any chat. Its inputs are the inputs of the tool that the step does
// not fix, and one for each {placeholder} of a fixed text, so a value mixes
// fixed words with fields; it gives the tool's answer as one record, result.
export const actionOf = (step, ctx) => (ctx.catalog?.actions || []).find((a) => a.addon === step.config?.addon && a.name === step.config?.tool)

// A tool that only reads changes nothing. Any other kind may write, send or
// delete: it needs a grant.
export const changes = (action) => !!action && action.kind !== 'read' && action.kind !== 'schema'

// Whether what a tool returns can hold text that other people wrote: a read
// tool that does not say otherwise, or any tool that declares reads_outside.
export const readsOutside = (action) => {
  if (!action) return false
  const e = action.effects || []
  if (e.includes('reads_outside')) return true
  return action.kind === 'read' && e.length === 0
}

const toolAct = (step) => `act.addons:${step.config?.addon}`

export default {
  kind: 'addon',
  icon: 'puzzle',
  label: 'automations.kinds.addon',
  create: (ctx, opts = {}) => {
    const a = opts.action || ctx.catalog?.actions?.[0]
    return { config: a ? { addon: a.addon, tool: a.name, args: {} } : { addon: '', tool: '', args: {} } }
  },
  title: (step, ctx) => actionOf(step, ctx)?.name || '',
  ports: (step, ctx) => {
    const a = actionOf(step, ctx)
    if (!a) return { takes: [], gives: [] }
    const fixed = step.config?.args || {}
    const open = (a.inputs || []).filter((f) => !(f.path in fixed))
    const texts = Object.keys(fixed).sort().map((k) => fixed[k]).filter((v) => typeof v === 'string')
    return {
      takes: [...open, ...placeholderInputs(open, ...texts)],
      gives: [{ path: 'result', type: 'record', label: '', description: '', ...(a.output?.length ? { fields: a.output } : {}) }],
    }
  },
  available: (ctx) => !!(ctx.catalog?.actions || []).length,
  problems: (step, ctx) => (actionOf(step, ctx) ? [] : [{ code: 'local.no_tool' }]),
  // An argument fixed in the step is no input any more: its line goes.
  fixedInputs: (step) => Object.keys(step.config?.args || {}),
  dropsStaleLinks: true,
  acts: (step, ctx) => (changes(actionOf(step, ctx)) ? [toolAct(step)] : []),
  ownsAct: (act) => act.startsWith('act.addons:'),
  // A tool that the catalog does not list (it failed to load, or the add-on
  // is gone) keeps its grant: the editor cannot tell what the tool does.
  keptActs: (step, ctx) => (actionOf(step, ctx) ? [] : [toolAct(step)]),
  eachable: true,
}
