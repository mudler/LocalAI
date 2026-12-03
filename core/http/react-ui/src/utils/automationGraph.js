// The graph of an automation in the editor: its steps and the lines between
// them, made from a workflow or from a one-step trigger, and turned back into
// a workflow. No React, so a node test drives it.
//
// A doc is { steps: [Step], links: [Link] } in the shape of the workflows
// API: a step is { id, kind, title, x, y, config, each, ask, retry,
// time_limit_seconds }, a line { from, field, to, input }. A line without a
// field is a "then" line: it orders two steps and carries no data.
import { KINDS, fixedInputs, followsSteps, kindOf, portsOf } from '../components/automations/nodes/registry.js'
import { typeOf } from './automationForm.js'

/** Where an automation opens: the editor of its trigger. */
export const editorPath = (id) => `/app/automations/${encodeURIComponent(id)}`

/** Where a workflow that no trigger starts opens. */
export const workflowEditorPath = (id) => `/app/automations/workflows/${encodeURIComponent(id)}`

export const START = 'start'
export const DO = 'do'
// Where the first steps sit, and how far apart the columns of Tidy up are.
export const COLUMN = 312
export const ROW_GAP = 40

/** The doc of a stored workflow. */
export function docFromWorkflow(wf) {
  const steps = (wf.steps || []).map((s) => ({ ...s, config: s.config || {} }))
  if (!steps.some((s) => s.kind === 'start')) steps.unshift({ id: START, kind: 'start', x: 0, y: 0, config: {} })
  return { steps, links: (wf.links || []).map((l) => ({ ...l })) }
}

/**
 * The doc of a one-step automation: its start, then what it does, from the
 * kind that takes the trigger.
 */
export function docFromTrigger(tr) {
  let step
  for (const k of KINDS) {
    const config = k.fromTrigger?.(tr)
    if (config) { step = { id: DO, kind: k.kind, x: COLUMN, y: 0, config }; break }
  }
  return { steps: [{ id: START, kind: 'start', x: 0, y: 0, config: {} }, step], links: [{ from: START, to: DO }] }
}

/** The reminders of a watch beside its workflow: drawn after the start, never saved in the workflow. */
export function withReminders(doc) {
  if (doc.steps.some((s) => s.kind === 'remind')) return doc
  const start = doc.steps.find((s) => s.kind === 'start') || { x: 0, y: 0 }
  const low = Math.max(start.y, ...doc.steps.map((s) => s.y + 120))
  return {
    steps: [...doc.steps, { id: 'reminders', kind: 'remind', x: start.x + COLUMN, y: low, config: {} }],
    links: [...doc.links, { from: start.id || START, to: 'reminders' }],
  }
}

/** The step of a one-step automation: the only step besides the start, or null. */
export function singleStep(doc) {
  const rest = doc.steps.filter((s) => s.kind !== 'start')
  return rest.length === 1 ? rest[0] : null
}

/**
 * Whether the doc is still a one-step automation that the trigger alone
 * holds: the start and one step whose kind allows it, joined by a "then" line.
 */
export function isSimple(doc) {
  const step = singleStep(doc)
  if (!step || !kindOf(step.kind).oneStep?.(step)) return false
  return doc.links.every((l) => !l.field && l.to === step.id)
}

const stepOf = (doc, id) => doc.steps.find((s) => s.id === id)

/** The steps after id, id included. */
export function downstream(doc, id) {
  const seen = new Set([id])
  let grew = true
  while (grew) {
    grew = false
    for (const l of doc.links) {
      if (seen.has(l.from) && !seen.has(l.to)) { seen.add(l.to); grew = true }
    }
  }
  return seen
}

/** The steps before id, id left out. */
export function upstream(doc, id) {
  const seen = new Set()
  const walk = (to) => {
    for (const l of doc.links) {
      if (l.to === to && !seen.has(l.from)) { seen.add(l.from); walk(l.from) }
    }
  }
  walk(id)
  return seen
}

/**
 * Adds a line. It returns { doc } or { error } with a reason: start (a start
 * takes nothing), self, loop or same (the line is there). A line into an
 * input replaces the line that filled it: an input takes one line.
 */
export function connect(doc, link) {
  const l = { from: link.from, to: link.to, ...(link.field ? { field: link.field, input: link.input || link.field } : {}) }
  const target = stepOf(doc, l.to)
  if (!target || !stepOf(doc, l.from)) return { error: 'missing' }
  if (target.kind === 'start') return { error: 'start' }
  if (l.from === l.to) return { error: 'self' }
  if (downstream(doc, l.to).has(l.from)) return { error: 'loop' }
  const same = (x) => x.from === l.from && x.to === l.to && (x.field || '') === (l.field || '') && (x.input || '') === (l.input || '')
  if (doc.links.some(same)) return { error: 'same' }
  const kept = doc.links.filter((x) => !(l.input && x.to === l.to && x.input === l.input))
  return { doc: { ...doc, links: [...kept, l] } }
}

/** The doc without the line at index i. */
export function removeLink(doc, i) {
  return { ...doc, links: doc.links.filter((_, n) => n !== i) }
}

/** The doc without a step and its lines. */
export function removeStep(doc, id) {
  return { steps: doc.steps.filter((s) => s.id !== id), links: doc.links.filter((l) => l.from !== id && l.to !== id) }
}

/** A new step id for a kind: no dots, unique in the doc. */
export function newStepId(doc, kind) {
  let n = 1
  while (doc.steps.some((s) => s.id === `${kind}${n}`)) n++
  return `${kind}${n}`
}

/** The column of each step: 0 for a step with no line in, else one more than its deepest source. */
export function depths(doc) {
  const d = {}
  const walk = (id, seen) => {
    if (d[id] != null) return d[id]
    if (seen.has(id)) return 0
    seen.add(id)
    const from = doc.links.filter((l) => l.to === id).map((l) => l.from)
    d[id] = from.length ? 1 + Math.max(...from.map((f) => walk(f, seen))) : 0
    return d[id]
  }
  for (const s of doc.steps) walk(s.id, new Set())
  return d
}

/** Where a new step goes: right of the step it follows (or of the whole graph), below anything in the way. */
export function placeNew(doc, after, heightOf = () => 160) {
  if (!doc.steps.length) return { x: 0, y: 0 }
  const at = after && stepOf(doc, after)
  const x = at ? at.x + COLUMN : Math.max(...doc.steps.map((s) => s.x)) + COLUMN
  let y = at ? at.y : Math.min(...doc.steps.map((s) => s.y))
  const column = doc.steps.filter((s) => Math.abs(s.x - x) < COLUMN / 2).sort((a, b) => a.y - b.y)
  for (const s of column) {
    if (s.y < y + heightOf({ kind: 'new' }) && s.y + heightOf(s) + ROW_GAP > y) y = s.y + heightOf(s) + ROW_GAP
  }
  return { x, y }
}

/** The doc laid out in columns by depth, each column ordered as its sources are. */
export function tidy(doc, heightOf = () => 160) {
  const d = depths(doc)
  const cols = []
  for (const s of doc.steps) (cols[d[s.id]] ||= []).push(s)
  const pos = {}
  cols.forEach((col, c) => {
    if (!col) return
    const want = (s) => {
      const ys = doc.links.filter((l) => l.to === s.id && pos[l.from]).map((l) => pos[l.from].y)
      return ys.length ? ys.reduce((a, b) => a + b, 0) / ys.length : s.y
    }
    const sorted = [...col].sort((a, b) => want(a) - want(b))
    let y = -Infinity
    for (const s of sorted) {
      const top = Math.round(Math.max(c ? want(s) : y === -Infinity ? 0 : y, y))
      pos[s.id] = { x: c * COLUMN, y: top }
      y = top + heightOf(s) + ROW_GAP
    }
  })
  return { ...doc, steps: doc.steps.map((s) => ({ ...s, ...(pos[s.id] || {}) })) }
}

/**
 * The problems the editor sees before the server checks: a step with no line
 * in, what its kind finds, and an input with no line. Each is
 * { step, code, input }.
 */
export function localProblems(doc, ctx) {
  const out = []
  for (const s of doc.steps) {
    const k = kindOf(s.kind)
    if (s.kind === 'start' || k.local) continue
    if (!doc.links.some((l) => l.to === s.id)) out.push({ step: s.id, code: 'local.unconnected' })
    for (const p of k.problems?.(s, ctx) || []) out.push({ step: s.id, ...p })
    const fixed = fixedInputs(s)
    for (const f of portsOf(s, ctx).takes) {
      if (f.required && !doc.links.some((l) => l.to === s.id && l.input === f.path) && !fixed.includes(f.path)) {
        out.push({ step: s.id, code: 'local.input_unlinked', input: f.path })
      }
    }
  }
  return out
}

/**
 * Whether a step asks a person first, as the server checked it (approvals:
 * the step id to { state, risky } of POST /workflows/check). Approvals are
 * opt-in: a step asks only when its approval is on (step.ask). state is
 * asks, skipped (its approval is on, but the approvals are off on the
 * server) or none; risky says that the step can send or delete. show says
 * whether the step panel shows "Before it runs". A step the server has not
 * seen yet shows nothing until the next check, unless its approval is on.
 */
export function approvalOf(step, approvals) {
  const a = approvals?.[step.id]
  const state = a?.state || ''
  const risky = !!a?.risky
  return { state, risky, skipped: state === 'skipped' && !!step.ask, show: risky || !!step.ask }
}

/**
 * Whether the editor warns about a step: it can send or delete, it may read
 * content that other people write, and its approval is off. The warning
 * does not stop the automation from being turned on.
 */
export function outsideUnasked(step, approvals, readsOutside) {
  return !step.ask && approvalOf(step, approvals).risky && !!readsOutside
}

/** How many steps of a saved workflow asked for an approval, and run without one because the approvals are off on the server. */
export function approvalsSkipped(wf) {
  return (wf?.steps || []).filter((s) => s.approval === 'skipped').length
}

// How long a step waits for an answer, in seconds: 1 hour, 4 hours, 1 day, 3 days.
export const ASK_WAITS = [3600, 14400, 86400, 259200]

/** The approval of a step that starts to ask: you, four hours, then it does not run. */
export function newAsk() {
  return { who: ['owner'], wait_seconds: 14400, if_no_answer: 'skip', message: '', can_edit: true }
}

/** Whether a step may read what other people write; a kind that cannot tell follows the start. */
export function agentReadsOutside(step, ctx, outsideStart) {
  return kindOf(step.kind).readsOutside?.(step, ctx, outsideStart) ?? outsideStart
}

/** The act grants the steps of a doc need. */
export function neededActs(doc, ctx) {
  return [...new Set(doc.steps.flatMap((s) => kindOf(s.kind).acts?.(s, ctx) || []))].sort()
}

/**
 * The grants a workflow asks for: those its steps need now, and any other
 * grant it has. A grant that follows the steps goes with the last step that
 * needed it, unless a step asks to keep it.
 */
export function workflowActs(doc, acts, ctx) {
  const unknown = new Set(doc.steps.flatMap((s) => kindOf(s.kind).keptActs?.(s, ctx, acts || []) || []))
  const kept = (acts || []).filter((a) => !followsSteps(a) || unknown.has(a))
  return [...new Set([...kept, ...neededActs(doc, ctx)])].sort()
}

/**
 * The body of a create or replace request of the workflow of a doc. Steps
 * that only the editor draws (the reminders of a watch) and their lines stay
 * out. meta holds name, description, version, trigger_id, project_id, limits,
 * acts and keep_details_seconds.
 */
export function workflowWrite(doc, meta, ctx) {
  const local = new Set(doc.steps.filter((s) => kindOf(s.kind).local).map((s) => s.id))
  const steps = doc.steps.filter((s) => !local.has(s.id)).map((s) => {
    const out = { id: s.id, kind: s.kind, x: Math.round(s.x), y: Math.round(s.y), config_version: s.config_version || 1, config: cleanConfig(s) }
    if (s.title) out.title = s.title
    for (const k of ['time_limit_seconds', 'retry', 'each', 'ask']) if (s[k]) out[k] = s[k]
    return out
  })
  const links = doc.links.filter((l) => !local.has(l.from) && !local.has(l.to)).map((l) => (l.field ? { from: l.from, field: l.field, to: l.to, input: l.input } : { from: l.from, to: l.to }))
  const acts = workflowActs(doc, meta.acts, ctx)
  return {
    name: meta.name, description: meta.description || undefined, version: meta.version || 0, trigger_id: meta.trigger_id || undefined,
    project_id: meta.project_id || undefined, steps, links, limits: meta.limits || {}, acts, keep_details_seconds: meta.keep_details_seconds,
  }
}

function cleanConfig(s) {
  const config = s.config || {}
  return kindOf(s.kind).clean?.(config) ?? config
}

/** The steps in run order: by column, then from the top. */
export function runOrder(doc) {
  const d = depths(doc)
  return [...doc.steps].sort((a, b) => d[a.id] - d[b.id] || a.y - b.y)
}

const holdsRecords = (f) => f.type === 'record' || (f.type === 'list' && (f.items === 'record' || !f.items))

/**
 * A field and every field inside it, as the server reads a path: a field of
 * the items of a list is a list of those values. For the "Use field" picker.
 */
export function fieldChoices(field, prefix = '', inList = false) {
  const path = prefix ? `${prefix}.${field.path}` : field.path
  const list = inList && field.type !== 'list' ? { ...field, path, type: 'list', items: field.type } : { ...field, path }
  const out = [list]
  if (holdsRecords(field)) {
    for (const f of field.fields || []) out.push(...fieldChoices(f, path, inList || field.type === 'list'))
  }
  return out
}

// The fields of a sample value: a record gives one field per key, a list
// of records the fields of its first items. Each keeps a short example.
function nestedSampleFields(value, depth = 0) {
  const rec = Array.isArray(value) ? Object.assign({}, ...value.slice(0, 5).filter((v) => v && typeof v === 'object' && !Array.isArray(v))) : value
  if (!rec || typeof rec !== 'object' || Array.isArray(rec) || depth > 4) return []
  return Object.keys(rec).slice(0, 50).map((path) => fieldOfSample(path, rec[path], depth + 1))
}

function fieldOfSample(path, v, depth) {
  const type = typeOf(v)
  if (type === 'record') return { path, type, fields: nestedSampleFields(v, depth) }
  if (type === 'list') {
    const first = v.find((x) => x != null)
    const items = first === undefined ? undefined : typeOf(first)
    return { path, type, ...(items ? { items } : {}), ...(items === 'record' ? { fields: nestedSampleFields(v, depth) } : {}) }
  }
  return { path, type, ...(v == null ? {} : { example: String(v).slice(0, 80) }) }
}

/**
 * An output with the fields of a sample value (the last test run of its
 * step) when it declares none, such as the result of a tool that does not
 * describe its answer. Declared fields win.
 */
export function withSample(field, sample) {
  if (sample === undefined || (field.fields || []).length || !(field.type === 'record' || field.type === 'list' || field.type === 'any')) return field
  const f = fieldOfSample(field.path, sample, 0)
  return f.type === field.type || field.type === 'any' ? { ...field, ...f, path: field.path } : field
}

/**
 * Every field of a step's outputs to pick: each output and the fields in
 * it, after the record that the outputs declared under one name make
 * (message for message.id and message.from).
 */
export function stepChoices(gives) {
  const heads = [...new Set(gives.map((f) => f.path.split('.')[0]).filter((h) => !gives.some((f) => f.path === h) && gives.some((f) => f.path.startsWith(`${h}.`))))]
  return [...heads.map((h) => resolveField(gives, h)), ...gives.flatMap((f) => fieldChoices(f))]
}

/**
 * The field a dot path names inside fields, as the server resolves a line:
 * through records and lists of records, any path inside one that declares
 * no fields (its type is then "any"). Null for a path that is not there.
 */
export function resolveField(fields, path) {
  for (const f of fields || []) {
    if (path === f.path) return f
    if (!path.startsWith(`${f.path}.`) || !(holdsRecords(f) || f.type === 'any')) continue
    if (!(f.fields || []).length) return { path, type: 'any' }
    const sub = resolveField(f.fields, path.slice(f.path.length + 1))
    if (!sub) continue
    return f.type === 'list' && sub.type !== 'list' ? { ...sub, path, type: 'list', items: sub.type === 'any' ? undefined : sub.type } : { ...sub, path }
  }
  // Fields declared under one name (message.id, message.from) are, together,
  // the record of that name, as the server reads them.
  const inner = (fields || []).filter((f) => f.path.startsWith(`${path}.`)).map((f) => ({ ...f, path: f.path.slice(path.length + 1) }))
  return inner.length ? { path, type: 'record', fields: inner } : null
}

/**
 * The fields a step can take from the steps before it: each output of each
 * step upstream, with the step. The start comes first.
 */
export function upstreamGives(doc, id, ctx) {
  const before = upstream(doc, id)
  const out = []
  for (const s of runOrder(doc)) {
    if (!before.has(s.id)) continue
    for (const f of portsOf(s, ctx).gives) out.push({ step: s, field: f })
  }
  return out
}

/** Whether a field of type from fits an input of type to: the same type, or an input that takes anything. */
export function typeFits(from, to) {
  return !from || !to || from === to || to === 'any' || from === 'any'
}

/**
 * Links the inputs a step reads but no line fills, from the nearest step
 * before it that gives a field of that name. Paths read their inputs from
 * their conditions, so a new condition joins its field without a drag.
 */
export function autoLink(doc, id, ctx) {
  const step = doc.steps.find((s) => s.id === id)
  if (!step) return doc
  const takes = portsOf(step, ctx).takes
  // The nearest step first; a field inside an output, or the fields
  // declared under one name, join too.
  const gives = upstreamGives(doc, id, ctx)
  const steps = [...new Map(gives.map((g) => [g.step.id, g.step])).values()].reverse()
  let next = doc
  for (const f of takes) {
    if (next.links.some((l) => l.to === id && l.input === f.path)) continue
    const src = steps.find((st) => resolveField(gives.filter((g) => g.step.id === st.id).map((g) => g.field), f.path))
    if (!src) continue
    const r = connect(next, { from: src.id, field: f.path, to: id, input: f.path })
    if (r.doc) next = r.doc
  }
  // A line into an input that the step no longer takes goes.
  const names = new Set(takes.map((f) => f.path))
  return { ...next, links: next.links.filter((l) => l.to !== id || !l.input || names.has(l.input)) }
}
