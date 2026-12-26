// The behaviors of the quick setup (schema.behaviors): named bundles of one
// profile of some sets, so a person picks by intent. A behavior holds no
// values of its own. Picking it applies each profile it names with the rules
// of its set (applyProfile), and it is current when every set it names holds
// that profile. Pure functions, so node tests drive them without a page.
//
// The options of these functions:
//   kind      the memory kind the profiles resolve for
//   rows      the ids of the speed rows that apply to the model; a pick of
//             another row is skipped. Omitted: every row of the schema.
//   modelMax  the trained context of the model, 0 when not known. While it
//             is not known, a behavior with a context size writes no context
//             and is read from its picks alone (contextKnown).
//   tight     (set, id) => true when the profile must use its tight settings

import {
  BATCH_SET, applyProfile, readItem, readProfile, resolveProfile, writeItem,
} from './engineSettings.js'

function profilesOf(schema, set) {
  if (set === BATCH_SET) return schema.profiles || []
  if (set.startsWith('speed:')) return schema.speedRows?.find(r => r.set === set)?.profiles || []
  return [...(schema.concurrency || []), ...(schema.promptCache || [])].filter(p => p.set === set)
}

const rowApplies = (set, rows) => !set.startsWith('speed:') || !rows || rows.includes(set.slice('speed:'.length))

/**
 * The resolved profiles a behavior applies, in the order of its picks:
 * [{ set, profile }]. A pick that names no profile of the schema, or a row
 * that does not apply, is left out.
 */
export function behaviorSteps(schema, behavior, { kind, rows, tight } = {}) {
  const out = []
  for (const [set, id] of Object.entries(behavior?.picks || {})) {
    if (!rowApplies(set, rows)) continue
    const p = profilesOf(schema, set).find(x => x.id === id)
    if (!p) continue
    out.push({ set, profile: resolveProfile(p, kind, Boolean(tight?.(set, id))) })
  }
  return out
}

/** Whether a behavior writes a context size: its picks alone do not make it. */
export const writesContext = (behavior) => Boolean(behavior?.longContext)

/**
 * Whether the context a behavior writes is known: a behavior with a context
 * size needs the trained context of the model (modelMax), which the memory
 * estimate gives when the server can read the model file. When it is not
 * known the behavior stays offered: it writes its picks and leaves the
 * context size as it is, so the backend keeps the window of the model.
 */
export const contextKnown = (behavior, modelMax) => !writesContext(behavior) || modelMax > 0

/** The context size a behavior writes: the trained context capped by its limit, or null. */
export function behaviorContext(behavior, modelMax) {
  if (!behavior?.longContext || !(modelMax > 0)) return null
  return Math.min(behavior.longContext, modelMax)
}

const contextItem = (schema) => schema.items.find(i => i.key === 'context_size')

/**
 * Whether a value map holds a behavior: every pick holds its profile, and its
 * context when the trained context is known. Without it, the picks alone
 * decide, as they are all such a pick wrote.
 */
export function holdsBehavior(schema, values, behavior, opts = {}) {
  const steps = behaviorSteps(schema, behavior, opts)
  if (!steps.length) return false
  for (const { set, profile } of steps) {
    const set0 = set === BATCH_SET ? '' : set
    if (readProfile(schema, values, { set: set0, kind: opts.kind }) !== profile.id) return false
  }
  const ctx = behaviorContext(behavior, opts.modelMax)
  if (ctx !== null) {
    const item = contextItem(schema)
    if (!item || Number(readItem(values, item)) !== ctx) return false
  }
  return true
}

/** The first behavior a value map holds, or null. */
export function heldBehavior(schema, values, opts = {}) {
  return (schema.behaviors || []).find(b => holdsBehavior(schema, values, b, opts)) || null
}

/**
 * Writes a behavior into a draft: each of its profiles, then its context. A
 * behavior without a context removes the context the held behavior wrote,
 * when the draft still has it, as a profile removes only what a profile
 * wrote.
 */
export function applyBehavior(schema, draft, behavior, opts = {}) {
  const from = heldBehavior(schema, draft, opts)
  for (const { profile } of behaviorSteps(schema, behavior, opts)) applyProfile(schema, draft, profile)
  const item = contextItem(schema)
  if (!item) return
  const ctx = behaviorContext(behavior, opts.modelMax)
  if (ctx !== null) {
    writeItem(draft, item, ctx)
    return
  }
  const old = from && from.id !== behavior.id ? behaviorContext(from, opts.modelMax) : null
  if (old !== null && Number(readItem(draft, item)) === old) writeItem(draft, item, undefined)
}

/** The value map a behavior would give: a copy of the values with it applied. */
export function withBehavior(schema, values, behavior, opts = {}) {
  const draft = { ...values }
  applyBehavior(schema, draft, behavior, opts)
  return draft
}
