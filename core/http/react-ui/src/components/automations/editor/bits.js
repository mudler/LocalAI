// The pure helpers of the editor: the title and height of a step, the tone
// of a run state, the state of each step of a run, and the words of a
// problem. Kept apart from the components so fast refresh keeps working.
import { kindOf, portsOf } from '../nodes/registry.js'

// The tone of the pill of a step in a run.
export const RUN_TONE = { done: 'ok', running: 'accent', queued: 'idle', waiting: 'warn', failed: 'error', skipped: 'idle', stopped: 'idle' }

// How long the runs of a workflow keep their details, in seconds.
export const KEEP_CHOICES = [0, 86400, 604800, 2592000]

// The title of a step: its own, the one its kind gives, or the kind.
export function stepTitle(step, ctx, t) {
  const k = kindOf(step.kind)
  if (k.fixedTitle) return k.fixedTitle(ctx) || t(k.label)
  return step.title || k.title?.(step, ctx) || t(k.label)
}

// The height a step takes on the canvas, for Tidy up and for a new step.
export function nodeHeight(takes, gives) {
  return 56 + 32 * (takes + gives) + (takes && gives ? 9 : 0) + (takes || gives ? 8 : 0)
}

export function heightOf(ctx) {
  return (s) => {
    if (!s.id) return 160
    const p = portsOf(s, ctx)
    return nodeHeight(p.takes.length, p.gives.length)
  }
}

// The state of each step in a run: the record of the whole step (item -1),
// else its last attempt.
export function stepStates(steps) {
  const out = {}
  const rec = {}
  for (const s of steps || []) {
    if (s.item === -1 || !(s.step_id in rec) || rec[s.step_id].item !== -1) { out[s.step_id] = s.status; rec[s.step_id] = s }
  }
  return { states: out, records: rec }
}

// The words of a problem: a translation of its code, else the server's own
// message. The codes are stable; a code with a dot is read with an underscore.
export function problemText(p, t, titleOf) {
  const key = `automations.problemCodes.${String(p.code || '').replaceAll('.', '_')}`
  const vars = { step: p.step ? titleOf(p.step) : '', field: p.field || p.input || '' }
  return t(key, { ...vars, defaultValue: p.message || p.code })
}

// The bounds the server checks on a step (the catalog's limits), with the
// engine's own for a server that does not send them.
const LIMITS = { max_retries: 3, each_cap: 50 }

/** The choices of "Try again": none up to the most the server accepts. */
export function retryChoices(catalog) {
  const max = catalog?.limits?.max_retries ?? LIMITS.max_retries
  return Array.from({ length: max + 1 }, (_, n) => n)
}

/** The most items a step runs for, once for each item. */
export function eachCap(catalog) {
  return catalog?.limits?.each_cap ?? LIMITS.each_cap
}
