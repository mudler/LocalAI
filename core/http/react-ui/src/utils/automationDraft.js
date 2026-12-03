// The draft of an automation's start and of what it does, shared by the
// wizard of a new automation and by the editor: a stored trigger becomes a
// draft, and a draft becomes the body of a create or replace request. No
// React, so a node test drives it.
import { emptyForm, emptyTrigger, triggerForm, triggerPayload } from './chatTrigger.js'
import { emptyWatch, watchForm, watchPayload } from './watch.js'
import { catalogFields, conditionsPayload, fieldsPayload } from './automationForm.js'

/** The draft of a new automation. */
export function emptyDraft() {
  const base = emptyTrigger()
  return {
    kind: 'changes', name: '', enabled: true,
    start: { addon: '', types: [], setup: {} },
    hook: { who: 'bearer', mode: 'generate', secret: '' },
    data: { from: 'paste', text: '', sample: null, fields: [] },
    conditions: [],
    task: { ...base, schedule: emptyForm() },
    watch: emptyWatch(),
    does: 'ask', prompt: '', gap: '', reads: '', writes: '', widget: '',
  }
}

const isAddonSource = (starts, source) => (starts || []).some((s) => s.kind === 'event' && s.addon === source)

/** The kind of start of a stored trigger: changes, webhook, schedule or file. */
export function startKind(tr, starts) {
  if (tr.kind === 'file') return 'file'
  if (tr.kind === 'schedule') return 'schedule'
  return tr.watch || isAddonSource(starts, tr.source) ? 'changes' : 'webhook'
}

let seq = 0
const conditionId = () => `c${Date.now().toString(36)}${seq++}`

/**
 * The draft of a stored trigger. starts are the starts of the catalog: they
 * tell an add-on event from a webhook. The old exact matches ("field=value")
 * become "is" conditions, as the server reads them.
 */
export function draftFromTrigger(tr, starts) {
  const base = emptyDraft()
  const task = { ...triggerForm(tr) }
  if (task.schedule.preset === 'file' || task.schedule.preset === 'event') task.schedule = { ...emptyForm(), preset: task.schedule.preset }
  const kind = startKind(tr, starts)
  const matches = (tr.matches || []).map((m) => {
    const i = m.indexOf('=')
    return i > 0 ? { id: conditionId(), path: m.slice(0, i).trim(), op: 'is', value: m.slice(i + 1).trim(), ignoreCase: false } : null
  }).filter(Boolean)
  const conditions = [...(tr.conditions || []).map((c) => ({
    id: conditionId(), path: c.path || '', op: c.op || 'is', value: c.value ?? '', ignoreCase: !!c.ignore_case, saved: c,
  })), ...matches]
  const watch = tr.watch ? watchForm(tr) : base.watch
  return {
    ...base,
    kind, name: tr.name || '', enabled: !!tr.enabled,
    start: kind === 'changes' ? { addon: tr.source || '', types: tr.watch ? watch.types : tr.event_type ? [tr.event_type] : [], setup: { ...(tr.setup || {}) } } : base.start,
    // A webhook keeps the sender name and the event type it was made with.
    hook: kind === 'webhook' ? { ...base.hook, source: tr.source || '', eventType: tr.event_type || '' } : base.hook,
    data: { from: 'hand', text: '', sample: null, fields: (tr.fields || []).map((f) => ({ path: f.path, type: f.type, required: !!f.required })) },
    conditions,
    task, watch,
    does: tr.watch ? 'remind' : 'ask',
    prompt: tr.prompt || '',
    gap: tr.min_gap_seconds ? String(tr.min_gap_seconds) : '',
    reads: tr.plan?.reads || '', writes: tr.plan?.writes || '', widget: tr.plan?.widget || '',
  }
}

/** The events of the installed add-ons, grouped by add-on. */
export function addonsOf(starts) {
  const map = new Map()
  for (const s of starts || []) {
    if (s.kind !== 'event') continue
    if (!map.has(s.addon)) map.set(s.addon, { id: s.addon, title: s.addon_title || s.addon, events: [] })
    map.get(s.addon).events.push(s)
  }
  return [...map.values()]
}

/** The events a draft of a change start takes: the types chosen, or all of them. */
export function chosenEvents(d, starts) {
  const addon = addonsOf(starts).find((a) => a.id === d.start.addon)
  if (!addon) return []
  return addon.events.filter((e) => d.start.types.length === 0 || d.start.types.includes(e.type))
}

/**
 * The one event whose setup a draft fills: the type chosen, or the only event
 * of the add-on. Null when there is none, or it has nothing to choose or to
 * describe. Everything about the choices comes from its declaration.
 */
export function setupEvent(d, starts) {
  if (d.kind !== 'changes') return null
  const chosen = chosenEvents(d, starts)
  const ev = chosen.length === 1 ? chosen[0] : null
  return ev && (ev.setup?.length || ev.describes) ? ev : null
}

/**
 * What keeps a change start from being saved: several types ticked where one
 * is taken ({ oneType }), no one event where the add-on is polled for one
 * ({ pickType }), or a required choice that is empty ({ missing: label }).
 * Null when the start is complete. A reminder watches the items themselves:
 * it takes several types and no setup.
 */
export function setupProblem(d, starts, does) {
  if (d.kind !== 'changes' || does === 'remind') return null
  if (d.start.types.length > 1) return { oneType: true }
  const chosen = chosenEvents(d, starts)
  if (!chosen.some((e) => e.detect === 'watch')) return null
  if (chosen.length !== 1) return { pickType: true }
  const item = (chosen[0].setup || []).find((s) => !s.optional && !d.start.setup?.[s.name])
  return item ? { missing: item.label || item.name } : null
}

/** The choices of a draft that the setup of an event names, empty ones left out. */
export function setupPayload(d, event) {
  return Object.fromEntries((event.setup || []).map((s) => [s.name, d.start.setup?.[s.name] || '']).filter(([, v]) => v))
}

/**
 * The starts with what the add-on described for the event of a draft: its own
 * fields added after the declared ones, and the values of the choices that
 * are listed at run time.
 */
export function describedStarts(starts, event, described) {
  if (!starts || !event || !described) return starts
  return starts.map((s) => {
    if (s.kind !== 'event' || s.addon !== event.addon || s.type !== event.type) return s
    const known = new Set((s.fields || []).map((f) => f.path))
    return {
      ...s,
      fields: [...(s.fields || []), ...(described.fields || []).filter((f) => !known.has(f.path))],
      setup: (s.setup || []).map((x) => (described.choices?.[x.name] ? { ...x, choices: described.choices[x.name] } : x)),
    }
  })
}

/** The fields the start of a draft gives, records opened, for "Only when…". */
export function draftFields(d, starts) {
  if (d.kind === 'webhook') return d.data.fields.filter((f) => f.path).map((f) => ({ ...f, example: f.example || '' }))
  if (d.kind === 'changes') {
    const seen = new Map()
    for (const e of chosenEvents(d, starts)) for (const f of catalogFields(e.fields)) if (!seen.has(f.path)) seen.set(f.path, f)
    return [...seen.values()]
  }
  return catalogFields((starts || []).find((s) => s.kind === d.kind && s.builtin)?.fields)
}

/** Whether a draft can remind: a change of items with a time that a watch takes. */
export function canRemind(d, starts, sources) {
  return d.kind === 'changes' && chosenEvents(d, starts).some((e) => e.watchable) && (sources || []).some((s) => s.id === d.start.addon)
}

/**
 * The body of a create or replace request of the trigger of a draft.
 *   does         ask, remind or flow (the trigger starts a workflow)
 *   name         the name to save (the typed one, or the made-up one)
 *   prompt       the prompt to save
 *   fields       the fields of the start (draftFields)
 *   delivery     the delivery part of the request, or null to keep it
 *   event        the event whose setup the start fills (setupEvent), or null
 *   starts       the starts of the catalog, or none
 */
export function triggerBody(d, { does, name, prompt, fields, delivery, event = null, starts = null }) {
  const task = {
    ...d.task, name, enabled: d.enabled, prompt,
    schedule: { ...d.task.schedule, preset: d.kind === 'file' ? 'file' : d.kind === 'schedule' ? d.task.schedule.preset : 'event' },
    source: d.kind === 'webhook' ? (d.hook.source || 'webhook') : d.start.addon,
    eventType: d.kind === 'changes' && d.start.types.length === 1 ? d.start.types[0] : d.kind === 'webhook' ? (d.hook.eventType || '') : '',
    matches: '', watch: null,
  }
  const body = triggerPayload(task)
  const filtered = d.kind === 'webhook' || d.kind === 'changes'
  if (d.kind === 'changes' && does === 'remind') {
    Object.assign(body, { source: d.start.addon, time_zone: d.task.zone, watch: watchPayload({ ...d.watch, source: d.start.addon, types: d.start.types }) })
    delete body.event_type
    delete body.matches
  }
  // A watched add-on is polled for one type: send it when the only choice
  // was never ticked.
  if (d.kind === 'changes' && does !== 'remind') {
    const chosen = chosenEvents(d, starts)
    if (chosen.length === 1 && chosen[0].detect === 'watch') body.event_type = chosen[0].type
  }
  if (event && does !== 'remind') {
    // The choices of the setup go with their type.
    body.event_type = event.type
    body.setup = setupPayload(d, event)
  }
  if (filtered) body.conditions = conditionsPayload(d.conditions, fields)
  if (d.kind === 'webhook') {
    body.fields = fieldsPayload(d.data.fields)
    if (d.hook.mode === 'own' && d.hook.secret) body.secret = d.hook.secret
  }
  const gapShown = d.kind === 'file' || filtered
  if (d.gap && gapShown) body.min_gap_seconds = Number(d.gap)
  // An empty field would keep the saved value: name the cleared ones.
  const plan = Object.fromEntries(['reads', 'writes', 'widget'].map((k) => [k, (d[k] || '').trim()]))
  if (plan.reads || plan.writes || plan.widget) body.plan = { reads: plan.reads || undefined, writes: plan.writes || undefined, widget: plan.widget || undefined }
  const clear = ['reads', 'writes', 'widget'].filter((k) => !plan[k])
  if (gapShown && !String(d.gap || '').trim()) clear.push('min_gap_seconds')
  if (clear.length) body.clear = clear
  if (delivery) body.delivery = delivery
  return body
}

/**
 * The replace body of a saved webhook that also keeps more, the fields of a
 * request it received. Everything else stays as the trigger has it.
 */
export function keepFieldsBody(trigger, more) {
  const d = draftFromTrigger(trigger, [])
  const known = new Set(d.data.fields.map((f) => f.path))
  d.data = { ...d.data, fields: [...d.data.fields, ...more.filter((f) => !known.has(f.path)).map((f) => ({ ...f, required: false }))] }
  const body = triggerBody(d, { does: 'ask', name: trigger.name, prompt: trigger.prompt, fields: draftFields(d), delivery: null })
  if (trigger.time_zone) body.time_zone = trigger.time_zone
  return body
}

/**
 * What the start of a draft gives to the next steps, as the server reads it:
 * the top-level fields of the add-on events, the first segments of the
 * webhook fields (a field inside another gives its record), { time, schedule }
 * for a schedule and { path, name } for a file.
 */
export function startPorts(d, starts) {
  if (d.kind === 'schedule') return [{ path: 'time', type: 'time' }, { path: 'schedule', type: 'text' }]
  if (d.kind === 'file') return [{ path: 'path', type: 'text' }, { path: 'name', type: 'text' }]
  if (d.kind === 'changes') {
    const seen = new Map()
    for (const e of chosenEvents(d, starts)) for (const f of e.fields || []) if (!seen.has(f.path)) seen.set(f.path, f)
    return [...seen.values()]
  }
  const out = []
  const at = new Map()
  for (const f of d.data.fields) {
    const [head, ...rest] = String(f.path || '').split('.')
    if (!head) continue
    if (at.has(head)) {
      if (rest.length) out[at.get(head)].type = 'record'
      out[at.get(head)].fields.push({ path: rest.join('.') || head, type: f.type })
      continue
    }
    at.set(head, out.length)
    out.push(rest.length ? { path: head, type: 'record', fields: [{ path: rest.join('.'), type: f.type }] } : { path: head, type: f.type, fields: [], example: f.example })
  }
  return out.map((f) => (f.type === 'record' ? f : { path: f.path, type: f.type, example: f.example }))
}
