// The rules of the Runtime tuning section of the model editor: the runtime
// settings of an engine, read from and written to the same flat value map the
// editor holds (dotted paths such as `parameters.temperature`, and the
// `options` list of "name:value" entries). Pure functions, so node tests can
// drive every rule without a browser.
//
// Nothing here knows an engine. Everything comes from the server: GET
// /api/engines names the engine of a model's backend, and GET
// /api/engines/{engine}/settings-schema lists its settings. Each setting is
// stored either under a YAML key or as an `options:` entry. The schema also
// carries the controls that write several settings at once (`combined`), the
// presets, the option names other parts of the editor own, and the
// capabilities: `command-line` (command preview and paste box) and
// `tensor-placement` (the placement block).

// --- values --------------------------------------------------------------------

const TRUE_WORDS = new Set(['true', '1', 'yes', 'on', 'enabled'])
const FALSE_WORDS = new Set(['false', '0', 'no', 'off', 'disabled'])

export const CAPABILITY_COMMAND_LINE = 'command-line'
export const CAPABILITY_TENSOR_PLACEMENT = 'tensor-placement'
export const CAPABILITY_DRAFTING = 'drafting'

// The model file key of every LocalAI model config. A pasted command names a
// file by its own path, so it is offered, not written.
export const MODEL_FILE_KEY = 'parameters.model'

/** "name:value" to { name, value }. A bare "name" has the value null. */
export function splitEntry(entry) {
  const text = String(entry).trim()
  const at = text.indexOf(':')
  if (at < 0) return { name: text, value: null }
  return { name: text.slice(0, at).trim(), value: text.slice(at + 1).trim() }
}

const listOf = (options) => (Array.isArray(options) ? options.map(String) : [])

/** All spellings of an option name in a schema, the canonical one first. */
export function optionNames(schema, name) {
  return schema?.aliases?.get(name) || [name]
}

/** The canonical spelling of an option name. */
export function canonicalOption(schema, name) {
  return optionNames(schema, name)[0]
}

/** The raw value text of an option (null for a bare entry), or undefined when absent. */
export function readOption(options, names) {
  for (const entry of listOf(options)) {
    const { name: n, value } = splitEntry(entry)
    if (names.includes(n)) return value
  }
  return undefined
}

/** The whole entry of an option, as written, or undefined when absent. */
export function readEntry(options, names) {
  return listOf(options).find(e => names.includes(splitEntry(e).name))
}

/**
 * A new options list with the option set to `text` (an entry "name:text"), or
 * removed when `text` is undefined. The first entry of any spelling is replaced
 * in place, the others are dropped, and every other entry stays as it is.
 * Returns undefined for an empty list, so the key leaves the file.
 */
export function writeOption(options, names, text) {
  return writeEntry(options, names, text === undefined ? undefined : `${names[0]}:${text}`)
}

/** Like writeOption, with the whole entry given as written ("no_op_offload", "-ot:x=CPU"). */
export function writeEntry(options, names, entry) {
  const out = []
  let placed = false
  for (const e of listOf(options)) {
    if (!names.includes(splitEntry(e).name)) { out.push(e); continue }
    if (!placed && entry !== undefined) out.push(entry)
    placed = true
  }
  if (!placed && entry !== undefined) out.push(entry)
  return out.length ? out : undefined
}

// --- the schema ------------------------------------------------------------------

const TYPE_ALIASES = {
  int: 'int', integer: 'int', int32: 'int', int64: 'int', uint: 'int',
  float: 'float', float32: 'float', float64: 'float', number: 'float', double: 'float',
  bool: 'bool', boolean: 'bool',
  string: 'string', str: 'string', enum: 'enum',
}

const groupId = (raw) => String(raw || '').toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_|_$/g, '')

/** The id of a setting: its YAML path, or "options.<canonical name>". */
export function itemId(item) {
  if (item.key) return item.key
  return `options.${item.names ? item.names[0] : item.option}`
}

/**
 * The settings-schema answer as a model the section can draw:
 *
 *   { id, name, binary, example, capabilities, groups, items, combined,
 *     presets, profiles, estimate, collapsed, reserved, placement, aliases }
 *
 * `presets` are the one-shot setups and `profiles` the exclusive quick setups
 * (presets with `profile: true`). `estimate` maps the fields of the VRAM
 * estimate request to setting ids.
 *
 * Each item is { id, name, key, option, names, type, enum, default, min, max,
 * doc, group, flag, env, hardware, composite }: `name` is the flag key of the server's table,
 * `key` the YAML path (or `option` and its spellings `names` for an options
 * entry), `flag` the first command-line spelling. A plain list of flags is read
 * too. Unknown types become strings, and a setting with neither a key nor an
 * option is dropped.
 */
export function normalizeSchema(raw) {
  const list = Array.isArray(raw) ? raw
    : Array.isArray(raw?.flags) ? raw.flags
    : []
  const aliases = new Map()
  const items = []
  const seen = new Set()
  const byName = new Map()
  for (const f of list) {
    if (!f) continue
    const isOption = f.target ? f.target === 'option' : Boolean(f.option && !f.key)
    const key = isOption ? undefined : (f.target ? f.path : f.key)
    const option = isOption ? f.option : undefined
    if (!key && !option) continue
    const names = option ? [String(option), ...(Array.isArray(f.option_aliases) ? f.option_aliases.map(String) : [])] : undefined
    const item = {
      name: f.key !== undefined && f.target ? String(f.key) : (key || option),
      key: key ? String(key) : undefined,
      option: option ? String(option) : undefined,
      names,
      enum: Array.isArray(f.enum) && f.enum.length ? f.enum.map(String) : undefined,
      // Named values of a setting that otherwise takes a whole number (auto, off as 0).
      named: Array.isArray(f.named) && f.named.length
        ? f.named.map(n => ({ value: String(n.value), word: String(n.word || n.value), aliases: Array.isArray(n.aliases) ? n.aliases.map(String) : [] }))
        : undefined,
      default: f.default,
      min: typeof f.min === 'number' ? f.min : undefined,
      max: typeof f.max === 'number' ? f.max : undefined,
      doc: f.doc ? String(f.doc) : '',
      group: groupId(f.group) || 'general',
      flag: Array.isArray(f.cli) && f.cli.length ? String(f.cli[0]) : (f.flag ? String(f.flag) : undefined),
      cli: Array.isArray(f.cli) ? f.cli.map(String) : [],
      // An option LocalAI's backend reads that the engine's command line lacks.
      localAIOnly: Boolean(f.localai_only),
      // The environment variable the backend sets from the option, and the
      // hardware the setting changes (it does nothing elsewhere).
      env: f.env ? String(f.env) : undefined,
      hardware: f.hardware ? String(f.hardware) : undefined,
      // A speed switch that can change the text a model writes, and the
      // measured line about it.
      changesOutput: Boolean(f.changes_output),
      quality: f.quality ? String(f.quality) : '',
    }
    item.type = item.enum ? 'enum' : (TYPE_ALIASES[String(f.type || '').toLowerCase()] || 'string')
    item.id = itemId(item)
    if (seen.has(item.id)) continue
    seen.add(item.id)
    if (names) for (const n of names) aliases.set(n, names)
    byName.set(item.name, item)
    items.push(item)
  }

  const idOf = (name) => byName.get(name)?.id
  const mapKeys = (obj) => {
    const out = {}
    for (const [k, v] of Object.entries(obj || {})) if (idOf(k)) out[idOf(k)] = v
    return out
  }

  const capabilities = Array.isArray(raw?.capabilities) ? raw.capabilities.map(String) : []
  let placement = null
  const ps = raw?.placement
  if (ps?.option && capabilities.includes(CAPABILITY_TENSOR_PLACEMENT)) {
    const names = [String(ps.option), ...(Array.isArray(ps.aliases) ? ps.aliases.map(String) : [])]
    const flagItem = items.find(i => i.option === ps.option)
    for (const n of names) aliases.set(n, names)
    placement = {
      option: String(ps.option),
      names,
      // The spellings the server reads back; any other spelling is raw text.
      recognised: [...new Set([String(ps.option), ...(flagItem?.cli || [])])],
      group: groupId(ps.group) || 'placement',
      modes: Array.isArray(ps.modes) ? ps.modes.map(String) : [],
      itemId: `options.${ps.option}`,
    }
    if (flagItem) flagItem.composite = true
  }

  const combined = (Array.isArray(raw?.combined) ? raw.combined : []).filter(c => c?.id && Array.isArray(c.keys)).map(c => {
    for (const k of c.keys) if (byName.get(k)) byName.get(k).composite = true
    return {
      id: String(c.id),
      flag: c.flag ? String(c.flag) : undefined,
      group: groupId(c.group) || 'general',
      doc: c.doc ? String(c.doc) : '',
      keys: c.keys.map(idOf).filter(Boolean),
      unset: mapKeys(c.unset),
      choices: (Array.isArray(c.choices) ? c.choices : []).map(ch => ({
        value: String(ch.value), label: ch.label ? String(ch.label) : String(ch.value), set: mapKeys(ch.set), doc: ch.doc ? String(ch.doc) : '',
      })),
    }
  })

  const presets = (Array.isArray(raw?.presets) ? raw.presets : []).filter(p => p?.id).map(p => ({
    id: String(p.id),
    name: p.name ? String(p.name) : String(p.id),
    description: p.description ? String(p.description) : '',
    settings: mapKeys(p.settings),
    placement: placement && p.placement && !p.profile ? p.placement : undefined,
    profile: Boolean(p.profile),
    set: p.profile && p.set ? String(p.set) : '',
    streams: Number(p.streams) > 0 ? Number(p.streams) : 0,
    bestFor: p.best_for ? String(p.best_for) : '',
    draftMode: p.profile && p.draft_mode ? String(p.draft_mode) : '',
    // Options entries (by name) another section writes, which the profile
    // removes and which must be absent for it to be current.
    clears: p.profile && Array.isArray(p.clears) ? p.clears.map(String) : [],
    memory: Object.fromEntries(Object.entries(p.profile && p.memory ? p.memory : {}).map(([kind, m]) => [kind, {
      settings: mapKeys(m?.settings),
      tight: mapKeys(m?.tight),
      minMemory: Number(m?.min_memory) || 0,
      minHostMemory: Number(m?.min_host_memory) || 0,
      unsupported: Boolean(m?.unsupported),
      note: m?.note ? String(m.note) : '',
    }])),
  }))

  const speedRows = normalizeSpeedRows(raw?.speed_rows, byName)

  const drafting = capabilities.includes(CAPABILITY_DRAFTING) ? normalizeDrafting(raw?.drafting, byName, aliases, items) : null

  const groups = Array.isArray(raw?.groups) ? raw.groups.map(groupId).filter(Boolean) : []
  for (const g of [...items.map(i => i.group), ...combined.map(c => c.group)]) if (!groups.includes(g)) groups.push(g)

  return {
    id: raw?.id ? String(raw.id) : '',
    name: raw?.name ? String(raw.name) : '',
    binary: raw?.binary ? String(raw.binary) : '',
    example: raw?.example ? String(raw.example) : '',
    capabilities,
    groups,
    items,
    combined,
    presets: presets.filter(p => !p.profile),
    // The quick setups: the batch profiles, and the concurrency ones (the
    // slot count), two independent choices.
    profiles: presets.filter(p => p.profile && p.set === ''),
    concurrency: presets.filter(p => p.profile && p.set === CONCURRENCY_SET),
    // The size of the prompt cache: Off, Automatic, Large.
    promptCache: presets.filter(p => p.profile && p.set === PROMPT_CACHE_SET),
    // The drafting setups: each picks a drafting mode (draftMode) and the
    // settings that suit one use. Only with the drafting capability.
    draftProfiles: drafting ? presets.filter(p => p.profile && p.set === DRAFTING_SET) : [],
    // Who places the model: llama.cpp's fitting (Auto) or the fields.
    placementProfiles: presets.filter(p => p.profile && p.set === PLACEMENT_SET),
    // The speed rows of the quick setup, each with one profile per level.
    speedRows,
    // Named bundles of one profile of some sets (utils/behaviors.js).
    behaviors: normalizeBehaviors(raw?.behaviors),
    memory: normalizeMemory(raw?.memory),
    // The groups drawn closed: rarely used or risky settings.
    collapsed: new Set(Array.isArray(raw?.collapsed_groups) ? raw.collapsed_groups.map(groupId) : []),
    // VRAM estimate request field -> setting id.
    estimate: Object.fromEntries(Object.entries(raw?.estimate || {}).filter(([, k]) => idOf(k)).map(([f, k]) => [f, idOf(k)])),
    reserved: new Set(Array.isArray(raw?.reserved_options) ? raw.reserved_options.map(String) : []),
    placement,
    drafting,
    aliases,
  }
}

// The set of the concurrency profiles.
export const CONCURRENCY_SET = 'concurrency'
// The set of the prompt cache profiles.
export const PROMPT_CACHE_SET = 'promptCache'
// The key of the default set (the batch) in a behavior's picks.
export const BATCH_SET = 'batch'
// The set of the drafting profiles.
export const DRAFTING_SET = 'drafting'
// The set of the placement profiles.
export const PLACEMENT_SET = 'placement'
// The group of the LocalAI speed switches. The editor draws them in the
// Advanced fold of the quick setup, not as a group of fields.
export const PATCHES_GROUP = 'localai_patches'
// The set of the profiles of one speed row: "speed:" and the row id.
export const speedSet = (rowId) => `speed:${rowId}`

const SPEED_LEVELS = ['off', 'auto', 'max']

// The speed rows of the schema (speed_rows), each with a profile per level.
// A level is a profile of its own set, so a row reads and writes like the
// other rows of the quick setup:
//   off   the row's Maximum option (max_key) unset, every switch false
//   auto  the Maximum option and every switch unset: each switch does what
//         its own default says
//   max   the Maximum option true and every switch unset: the backend turns
//         on the switches that take part in it, only on the devices where
//         they were measured
// The Maximum option is drawn only as the max level of its row (maxOfRow),
// never as a field. Older files wrote the max level as every Maximum switch
// true; the max profile reads that form too (legacy), so such a file shows
// Maximum and keeps its values until another level is picked. A server
// without max_key gets that older form as its max level.
// The switches carry what the server says about them: whether they change
// the output and the measured line. An item gets the same, for the list of
// single switches.
function normalizeSpeedRows(raw, byName) {
  const rows = []
  for (const r of Array.isArray(raw) ? raw : []) {
    if (!r?.id || !Array.isArray(r.switches)) continue
    const switches = r.switches.filter(s => byName.get(s?.key)).map(s => {
      const item = byName.get(s.key)
      const sw = {
        id: item.id, key: String(s.key), option: item.option,
        changesOutput: Boolean(s.changes_output), quality: s.quality ? String(s.quality) : '', maximum: Boolean(s.maximum),
      }
      item.speedRow = String(r.id)
      return sw
    })
    if (!switches.length) continue
    const levels = SPEED_LEVELS.filter(l => (Array.isArray(r.levels) ? r.levels : ['off', 'auto']).includes(l))
    const maxItem = levels.includes('max') && r.max_key ? byName.get(r.max_key) : undefined
    if (maxItem) maxItem.maxOfRow = String(r.id)
    const old = Object.fromEntries(switches.map(s => [s.id, s.maximum ? true : null]))
    const settings = (level) => {
      if (level === 'max' && !maxItem) return old
      const out = Object.fromEntries(switches.map(s => [s.id, level === 'off' ? false : null]))
      if (maxItem) out[maxItem.id] = level === 'max' ? true : null
      return out
    }
    const legacy = maxItem ? { ...old, [maxItem.id]: null } : null
    const set = speedSet(r.id)
    rows.push({
      id: String(r.id), set, levels, switches, quality: r.quality ? String(r.quality) : '', needs: r.needs ? String(r.needs) : '',
      maxItem: maxItem ? maxItem.id : '',
      profiles: levels.map(level => ({
        id: level, level, row: String(r.id), name: level, description: '', settings: settings(level),
        ...(level === 'max' && legacy ? { legacy } : {}),
        profile: true, set, streams: 0, bestFor: '', draftMode: '', clears: [], memory: {}, placement: undefined,
      })),
    })
  }
  return rows
}

// The behaviors of the schema: { id, name, description, picks, longContext }.
// picks maps a set (BATCH_SET, a profile set, or speed:<row>) to the id of
// one of its profiles; the server checks that each one exists.
function normalizeBehaviors(raw) {
  return (Array.isArray(raw) ? raw : []).filter(b => b?.id && b.picks && typeof b.picks === 'object').map(b => ({
    id: String(b.id),
    name: b.name ? String(b.name) : String(b.id),
    description: b.description ? String(b.description) : '',
    picks: Object.fromEntries(Object.entries(b.picks).map(([k, v]) => [String(k), String(v)])),
    longContext: Number(b.long_context) > 0 ? Number(b.long_context) : 0,
  }))
}

// The memory kinds, in the order the editor offers them.
export const MEMORY_KINDS = ['unified', 'discrete', 'system']

// The memory description of the schema: { fallback, fitFraction, kinds, advice }
// where kinds is [{ kind, label, doc }] and advice [{ id, control, kind,
// value, avoid, doc }]. Null when the engine has none.
function normalizeMemory(raw) {
  if (!raw || !Array.isArray(raw.kinds)) return null
  return {
    fallback: MEMORY_KINDS.includes(raw.fallback) ? raw.fallback : 'discrete',
    fitFraction: Number(raw.fit_fraction) > 0 ? Number(raw.fit_fraction) : 1,
    kinds: raw.kinds.filter(k => MEMORY_KINDS.includes(k?.kind)).map(k => ({
      kind: k.kind, label: String(k.label || k.kind), doc: String(k.doc || ''),
    })),
    advice: (Array.isArray(raw.advice) ? raw.advice : []).filter(a => a?.id && a.control).map(a => ({
      id: String(a.id), control: String(a.control), kind: String(a.kind), value: String(a.value),
      avoid: Array.isArray(a.avoid) ? a.avoid.map(String) : [], doc: String(a.doc || ''),
    })),
  }
}

// The drafting capability as the Drafting section reads it:
//   { group, typeItem, modelItem, offType, streams, length, modes }
// streams is { option, names, default, doc, item } where item is the setting
// of the table when the engine lists one (the backend reads the option either
// way). Each mode is { id, label, doc, note, types, model, needs, auto, set,
// fields }, with set and fields as setting ids. length is the draft length
// choice drawn under every mode but Off, or null (see normalizeLength). The
// kind, the model, the streams and the length settings are marked `drafting`,
// so no other part draws them. Null
// when the description names a setting the table lacks.
function normalizeDrafting(raw, byName, aliases, items) {
  const typeItem = byName.get(raw?.type_key)
  const modelItem = byName.get(raw?.model_key)
  if (!typeItem || !modelItem || !Array.isArray(raw?.modes) || raw.modes.length === 0) return null
  const idOf = (name) => byName.get(name)?.id
  let streams = null
  if (raw.streams?.option) {
    const option = String(raw.streams.option)
    let item = items.find(i => i.option === option)
    if (!item) {
      // A plain option the table does not list: a setting of its own, so it
      // reads, writes, validates and lists its changes like any other.
      item = {
        name: option, option, names: [option], type: 'int', min: 0, group: typeItem.group,
        default: raw.streams.default, doc: String(raw.streams.doc ?? ''), cli: [], localAIOnly: true,
      }
      item.id = itemId(item)
      items.push(item)
      byName.set(option, item)
    }
    for (const n of item.names) aliases.set(n, item.names)
    item.drafting = true
    streams = { option, names: item.names, default: String(raw.streams.default ?? ''), fixedDefault: String(raw.streams.fixed_default ?? ''), doc: String(raw.streams.doc ?? ''), item }
  }
  typeItem.drafting = true
  modelItem.drafting = true
  const length = normalizeLength(raw.length, byName)
  const modes = raw.modes.filter(m => m?.id).map(m => ({
    id: String(m.id),
    label: m.label ? String(m.label) : String(m.id),
    doc: m.doc ? String(m.doc) : '',
    note: m.note ? String(m.note) : '',
    types: Array.isArray(m.types) ? m.types.map(String) : [],
    model: Boolean(m.model),
    needs: m.needs ? String(m.needs) : '',
    auto: Boolean(m.auto),
    unset: Boolean(m.unset),
    set: Object.fromEntries(Object.entries(m.set || {}).filter(([k]) => idOf(k)).map(([k, v]) => [idOf(k), v])),
    fields: (Array.isArray(m.fields) ? m.fields : []).map(idOf).filter(Boolean),
  }))
  return {
    group: groupId(raw.group) || typeItem.group,
    typeItem,
    modelItem,
    offType: raw.off_type ? String(raw.off_type) : '',
    streams,
    length,
    modes,
  }
}

// The draft length choice: { item, legacy, max, choices, auto, off, aliases,
// legacyTrue, legacyFalse }. item is the enum setting the choice writes,
// choices its values without off. legacy is an older bool setting item
// replaces, or null. Null without the enum setting.
function normalizeLength(raw, byName) {
  const item = byName.get(String(raw?.key ?? ''))
  if (!item?.enum) return null
  const legacy = byName.get(String(raw.legacy_key ?? '')) || null
  item.drafting = true
  if (legacy) legacy.drafting = true
  const off = String(raw.off ?? '')
  return {
    item,
    legacy,
    // The setting of the longest draft, which Automatic picks when unset.
    max: byName.get(String(raw.max_key ?? '')) || null,
    choices: item.enum.filter(v => v !== off),
    auto: String(raw.auto ?? ''),
    off,
    aliases: { ...(raw.aliases || {}) },
    legacyTrue: String(raw.legacy_true ?? ''),
    legacyFalse: String(raw.legacy_false ?? ''),
  }
}

/** Whether the schema lists a capability. */
export function hasCapability(schema, capability) {
  return Boolean(schema?.capabilities?.includes(capability))
}

/** Whether a setting is drawn by a combined control or by the placement block. */
export function isComposite(item) {
  return Boolean(item.composite)
}

/**
 * The settings of the drafting group that no mode draws: the "more options"
 * under the modes (draft threads, devices, other n-gram kinds...).
 */
export function draftingMoreItems(schema) {
  const d = schema.drafting
  if (!d) return []
  const drawn = new Set(d.modes.flatMap(m => m.fields))
  return schema.items.filter(i => i.group === d.group && !isComposite(i) && !i.drafting && !drawn.has(i.id))
}

/**
 * The blocks of the section, in the schema's group order:
 *   { id, items, combined, placement, collapsed, drafting }
 * A group is drawn when it has a setting of its own or a combined control;
 * the placement group is drawn only for an engine with that capability. The
 * drafting group is the Drafting section, with its other settings as items.
 */
export function groupItems(schema) {
  const out = []
  for (const g of schema.groups) {
    if (schema.placement && g === schema.placement.group) {
      out.push({ id: g, items: [], combined: [], placement: true })
      continue
    }
    if (schema.drafting && g === schema.drafting.group) {
      out.push({ id: g, items: draftingMoreItems(schema), combined: [], placement: false, drafting: true })
      continue
    }
    const items = schema.items.filter(i => i.group === g && !isComposite(i) && !i.drafting && !i.maxOfRow)
    const combined = schema.combined.filter(c => c.group === g)
    if (items.length || combined.length) out.push({ id: g, items, combined, placement: false, collapsed: Boolean(schema.collapsed?.has(g)) })
  }
  return out
}

// --- reading and writing one setting ------------------------------------------------

function typed(item, text) {
  if (text === undefined) return undefined
  if (item.type === 'bool') {
    if (text === null || text === true) return true
    if (text === false) return false
    const w = String(text).toLowerCase()
    if (TRUE_WORDS.has(w)) return true
    if (FALSE_WORDS.has(w)) return false
    return undefined
  }
  if (item.type === 'int' || item.type === 'float') {
    if (text === null || text === '') return undefined
    const n = Number(text)
    return Number.isFinite(n) ? n : undefined
  }
  if (text === null) return undefined
  return String(text)
}

const namesOf = (item) => item.names || [item.option]

/** The value of a setting in a flat value map, or undefined when unset. */
export function readItem(values, item) {
  if (item.key) {
    const v = values[item.key]
    return v === null ? undefined : typed(item, v)
  }
  return typed(item, readOption(values.options, namesOf(item)))
}

/** Sets (or, with undefined, unsets) a setting in a draft value map. */
export function writeItem(draft, item, value) {
  if (item.key) {
    if (value === undefined || value === null || value === '') delete draft[item.key]
    else draft[item.key] = value
    return
  }
  const text = value === undefined || value === null || value === '' ? undefined : String(value)
  const next = writeOption(draft.options, namesOf(item), text)
  if (next === undefined) delete draft.options
  else draft.options = next
}

/**
 * The named value of a setting with named values that a value holds, matched
 * by value or alias without regard to case, or undefined (unset, or a number).
 */
export function namedChoice(item, value) {
  if (!item.named || value === undefined || value === null) return undefined
  const v = String(value).trim().toLowerCase()
  return item.named.find(n => n.value === v || n.aliases.includes(v))?.value
}

/**
 * Checks the text typed for a setting. Returns { ok, value } or
 * { ok: false, error, params }; error is a key under engineSettings.errors.
 * Empty text is valid and means "not set".
 */
export function validate(item, text) {
  const s = String(text ?? '').trim()
  if (s === '') return { ok: true, value: undefined }
  if (item.named) {
    const named = namedChoice(item, s)
    if (named !== undefined) return { ok: true, value: named }
    const got = validate({ ...item, named: undefined, type: 'int' }, s)
    return got.ok ? { ok: true, value: String(got.value) } : got
  }
  if (item.type === 'int' || item.type === 'float') {
    const n = Number(s)
    if (!Number.isFinite(n) || (item.type === 'int' && !/^-?\d+$/.test(s))) {
      return { ok: false, error: item.type === 'int' ? 'notInteger' : 'notNumber' }
    }
    if (item.min !== undefined && n < item.min) {
      return item.max !== undefined ? { ok: false, error: 'range', params: { min: item.min, max: item.max } } : { ok: false, error: 'min', params: { min: item.min } }
    }
    if (item.max !== undefined && n > item.max) {
      return item.min !== undefined ? { ok: false, error: 'range', params: { min: item.min, max: item.max } } : { ok: false, error: 'max', params: { max: item.max } }
    }
    return { ok: true, value: n }
  }
  if (item.type === 'enum' && !item.enum.includes(s)) return { ok: false, error: 'enum', params: { values: item.enum.join(', ') } }
  if (item.option && s.includes(':') && item.type === 'string') return { ok: false, error: 'colon' }
  return { ok: true, value: s }
}

// --- combined controls ---------------------------------------------------------------

const itemById = (schema, id) => schema.items.find(i => i.id === id)
const isUnsetChoice = (choice) => Object.values(choice.set).every(v => v === null || v === undefined)

/**
 * The choice of a combined control that a value map holds. With every key
 * unset, the choice that sets nothing. Else the last choice whose non-null
 * values all equal the values in the map (the control's `unset` value for a
 * missing key).
 */
export function readCombined(schema, values, combined) {
  const read = (id) => {
    const item = itemById(schema, id)
    return item ? readItem(values, item) : undefined
  }
  const blank = combined.choices.find(isUnsetChoice)
  if (combined.keys.every(id => read(id) === undefined)) return blank?.value ?? combined.choices[0]?.value
  for (let i = combined.choices.length - 1; i >= 0; i--) {
    const ch = combined.choices[i]
    if (isUnsetChoice(ch)) continue
    const fits = Object.entries(ch.set).every(([id, v]) => v === null || v === undefined || (read(id) ?? combined.unset[id]) === v)
    if (fits) return ch.value
  }
  return blank?.value ?? combined.choices[0]?.value
}

/** Writes the settings of a choice of a combined control into a draft. */
export function writeCombined(schema, draft, combined, value) {
  const ch = combined.choices.find(c => c.value === value) || combined.choices.find(isUnsetChoice)
  if (!ch) return
  for (const id of combined.keys) {
    const item = itemById(schema, id)
    if (!item) continue
    const v = ch.set[id]
    writeItem(draft, item, v === null ? undefined : v)
  }
}

// --- tensor placement -----------------------------------------------------------------

// The server builds and reads the placement entries (POST
// /api/engines/{engine}/placement), so the pattern rules live in one place.
// These helpers only shape the request and the answer, and check a raw value
// typed by hand.
//
// A choice on screen:
//   { mode: 'off' }                                        nothing written
//   { mode: 'experts' }                                    experts_cpu_all
//   { mode: 'ranges', ranges: [{ from, to }] }             experts_cpu_layers
//   { mode: 'rest', gpuLayers: N, totalLayers: '' | M }    first_layers_gpu
//   { mode: 'raw', raw }                                   written as typed

export const SERVER_MODE = { experts: 'experts_cpu_all', ranges: 'experts_cpu_layers', rest: 'first_layers_gpu' }
const isCount = (v) => /^\d+$/.test(String(v ?? '').trim())

/** The screen modes an engine offers: off, its server modes, and raw. */
export function placementModes(placement) {
  const server = Object.keys(SERVER_MODE).filter(m => !placement?.modes?.length || placement.modes.includes(SERVER_MODE[m]))
  const order = ['off', 'experts', 'ranges', 'rest', 'raw']
  return order.filter(m => m === 'off' || m === 'raw' || server.includes(m))
}

/**
 * The placement to send to the server for a choice, { placement } or
 * { error } (a key under engineSettings.errors) when the typed numbers do not
 * validate. 'off' and 'raw' need no request and give null.
 */
export function placementRequest(choice) {
  const mode = SERVER_MODE[choice?.mode]
  if (!mode) return null
  if (choice.mode === 'experts') return { placement: { mode } }
  if (choice.mode === 'ranges') {
    const ranges = choice.ranges || []
    if (!ranges.length || ranges.some(r => !isCount(r.from) || !isCount(r.to) || Number(r.to) < Number(r.from))) {
      return { error: 'layerRange' }
    }
    return { placement: { mode, layers: ranges.map(r => ({ from: Number(r.from), to: Number(r.to) })) } }
  }
  if (!isCount(choice.gpuLayers)) return { error: 'notInteger' }
  const placement = { mode, first_gpu_layers: Number(choice.gpuLayers) }
  const total = String(choice.totalLayers ?? '').trim()
  if (total !== '') {
    if (!isCount(total)) return { error: 'notInteger' }
    placement.total_layers = Number(total)
  }
  return { placement }
}

/** The choice that shows a placement the server read from an entry. */
export function choiceFromPlacement(placement, raw) {
  switch (placement?.mode) {
    case 'experts_cpu_all': return { mode: 'experts' }
    case 'experts_cpu_layers': return { mode: 'ranges', ranges: (placement.layers || []).map(r => ({ from: r.from, to: r.to })) }
    case 'first_layers_gpu': return { mode: 'rest', gpuLayers: placement.first_gpu_layers ?? 0, totalLayers: placement.total_layers ? placement.total_layers : '' }
    default: return raw ? { mode: 'raw', raw } : { mode: 'off' }
  }
}

/**
 * Checks a placement value typed by hand: comma separated "pattern=buffer"
 * entries, each pattern a valid regex. Returns null when valid, else
 * { error, params }.
 */
export function validateOverride(value) {
  const raw = String(value ?? '').trim()
  if (raw === '') return null
  for (const entry of raw.split(',')) {
    const at = entry.lastIndexOf('=')
    const pattern = entry.slice(0, at).trim()
    const target = entry.slice(at + 1).trim()
    if (at < 0 || !pattern || !target) return { error: 'overrideShape', params: { entry } }
    if (!/^[A-Za-z0-9_]+$/.test(target)) return { error: 'overrideTarget', params: { target } }
    try { new RegExp(pattern) } catch { return { error: 'overrideRegex', params: { entry: pattern } } }
  }
  return null
}

/** The value of a placement entry "<option>:pattern" (the server answers the whole entry). */
export function patternOf(placement, option) {
  if (option === undefined || option === null) return undefined
  const { name, value } = splitEntry(option)
  return placement.names.includes(name) ? (value ?? '') : String(option)
}

// --- raw options -----------------------------------------------------------------------

/** The option names (every spelling) the form owns, so they are not raw options. */
export function ownedOptionNames(schema) {
  const out = new Set(schema.reserved)
  for (const item of schema.items) if (item.option) for (const n of namesOf(item)) out.add(n)
  if (schema.placement) for (const n of schema.placement.names) out.add(n)
  if (schema.drafting?.streams) for (const n of schema.drafting.streams.names) out.add(n)
  return out
}

/** The options entries the form does not own, as text. */
export function rawOptions(options, owned) {
  return listOf(options).filter(e => !owned.has(splitEntry(e).name))
}

/**
 * The options list with its raw entries replaced by `raw`, keeping the owned
 * entries where they are. Returns undefined for an empty list.
 */
export function replaceRawOptions(options, owned, raw) {
  const queue = raw.map(String)
  const out = []
  for (const entry of listOf(options)) {
    if (owned.has(splitEntry(entry).name)) out.push(entry)
    else if (queue.length) out.push(queue.shift())
  }
  out.push(...queue)
  return out.length ? out : undefined
}

/**
 * Checks a raw option entry. Returns null when valid, else { error, params }:
 * empty text, or a name the form already sets (it would be set twice).
 */
export function validateRawOption(entry, owned) {
  const text = String(entry ?? '').trim()
  if (text === '') return { error: 'empty' }
  const { name } = splitEntry(text)
  if (!name) return { error: 'empty' }
  if (owned.has(name)) return { error: 'owned', params: { name } }
  return null
}

/** The raw option that keeps an unmapped command-line flag: "--flag:value" or "--flag". */
export function rawOptionFor({ flag, value }) {
  let f = String(flag || '').trim()
  if (!f.startsWith('-')) f = `--${f}`
  const v = value === undefined || value === null ? '' : String(value).trim()
  return v === '' ? f : `${f}:${v}`
}

// --- whole-setup presets ------------------------------------------------------------------

/**
 * Writes a preset into a draft. `placementEntry` is the entry the server
 * built for the preset's placement, when it has one. A setting the schema
 * does not have is skipped, and a null value unsets the setting.
 */
export function applyPreset(schema, draft, preset, placementEntry) {
  for (const [id, value] of Object.entries(preset.settings)) {
    const item = itemById(schema, id)
    if (item) writeItem(draft, item, value)
  }
  if (preset.clears?.length) {
    const rest = listOf(draft.options).filter(e => !preset.clears.includes(splitEntry(e).name))
    if (rest.length) draft.options = rest
    else delete draft.options
  }
  if (preset.placement && placementEntry && schema.placement) {
    const next = writeEntry(draft.options, schema.placement.names, placementEntry)
    if (next) draft.options = next
  }
}

// --- quick setup profiles -------------------------------------------------------------------

// The id of the quick setup choice that keeps the fields as they are.
export const CUSTOM_PROFILE = 'custom'

/**
 * A profile as it applies on a memory kind: its settings with the kind's
 * merged over them, and the kind's tight settings too when `tight` (the
 * estimate does not fit). The result carries `kind` and `tight`, so applying
 * it reads the current profile on the same kind.
 */
export function resolveProfile(profile, kind, tight = false) {
  const m = profile?.memory?.[kind]
  const settings = { ...profile.settings, ...(m?.settings || {}), ...(tight && m ? m.tight : {}) }
  return { ...profile, settings, kind, tight: Boolean(tight && m && Object.keys(m.tight).length) }
}

// The profiles of a set.
function profilesIn(schema, set = '') {
  if (set === DRAFTING_SET) return schema?.draftProfiles || []
  if (set === PLACEMENT_SET) return schema?.placementProfiles || []
  if (set.startsWith('speed:')) return schema?.speedRows?.find(r => r.set === set)?.profiles || []
  if (set === PROMPT_CACHE_SET) return schema?.promptCache || []
  return set ? schema?.concurrency || [] : schema?.profiles || []
}

function holds(schema, values, settings) {
  return Object.entries(settings).every(([id, want]) => {
    const item = itemById(schema, id)
    if (!item) return true
    const got = readItem(values, item)
    if (want === null || want === undefined) return got === undefined
    return got !== undefined && String(got) === String(want)
  })
}

/**
 * The profile a value map holds, resolved for the memory kind: the first one
 * of the set whose every setting has its value (unset for null), with or
 * without its tight settings; else null. Numbers and booleans are compared
 * as written, so "2048" in a file matches 2048. A profile that picks a
 * drafting mode also needs `mode`, the drafting mode the values show
 * (utils/drafting.js).
 */
export function heldProfile(schema, values, { set = '', kind, mode } = {}) {
  for (const p of profilesIn(schema, set)) {
    if (p.draftMode && p.draftMode !== mode) continue
    if (p.clears?.length && listOf(values.options).some(e => p.clears.includes(splitEntry(e).name))) continue
    const plain = resolveProfile(p, kind, false)
    if (holds(schema, values, plain.settings)) return plain
    const tight = resolveProfile(p, kind, true)
    if (tight.tight && holds(schema, values, tight.settings)) return tight
    // The older form of the profile: it reads as the profile, with the
    // settings it holds, so a pick of another profile replaces them.
    if (p.legacy && holds(schema, values, p.legacy)) return { ...plain, settings: p.legacy, legacy: true }
  }
  return null
}

// The most slots the Custom choice takes. The engine has no limit of its own,
// so this one keeps a typing slip from asking for thousands of slots.
export const MAX_SLOTS = 256

/**
 * The number of slots a text names: { ok: true, value } for a whole number
 * from 1 to MAX_SLOTS, else { ok: false, error } with error integer, min or
 * max (the key of the plain-words message). Nothing is clamped.
 */
export function validateSlots(text) {
  const s = String(text ?? '').trim()
  if (!/^\d+$/.test(s)) return { ok: false, error: 'integer' }
  const n = Number(s)
  if (n < 1) return { ok: false, error: 'min' }
  if (n > MAX_SLOTS) return { ok: false, error: 'max' }
  return { ok: true, value: n }
}

/** The slot count a value map holds in `parallel` (a whole number of at least 1), or undefined. */
export function readSlots(schema, values) {
  const item = schema.items.find(i => i.name === 'parallel')
  const v = item ? readItem(values, item) : undefined
  return Number.isInteger(v) && v >= 1 ? v : undefined
}

/**
 * The profile that writes N slots (the Custom choice of the concurrency set):
 * the profile with the most streams not above N, with its slots set to N, so
 * the values that depend on the load (paged serving, GPU sampling and no
 * drafting from 16, the 8-bit cache from 32) are the ones a built-in choice
 * of that size writes. Below the smallest profile, Default's unset values and
 * the one slot. Null when the engine has no slot setting or no profile.
 */
export function slotsProfile(schema, n) {
  const item = schema.items.find(i => i.name === 'parallel')
  const sized = schema.concurrency.filter(p => p.streams > 0 && p.streams <= n).sort((a, b) => b.streams - a.streams)
  const base = sized[0] || schema.concurrency.find(p => p.streams === 0)
  if (!item || !base) return null
  return { ...base, id: 'streamsCustom', name: 'Custom', streams: n, settings: { ...base.settings, [item.id]: n } }
}

/** The id of the profile a value map holds, else CUSTOM_PROFILE. */
export function readProfile(schema, values, opts = {}) {
  return heldProfile(schema, values, opts)?.id || CUSTOM_PROFILE
}

/**
 * Writes a profile into a draft. When the draft holds another profile of the
 * same set, the settings that profile sets and the new one does not list
 * are unset first: a value is removed only when it came from a profile. So
 * Default after 32+ streams removes the 8-bit KV cache that 32+ wrote, and
 * keeps one the person set. A profile from resolveProfile is matched on its
 * own memory kind. `mode` is the drafting mode the draft shows, for the
 * drafting profiles (utils/drafting.js applyDraftProfile writes their mode).
 */
export function applyProfile(schema, draft, profile, { mode } = {}) {
  let from = heldProfile(schema, draft, { set: profile.set || '', kind: profile.kind, mode })
  // A slot count typed in the Custom choice wrote the values of a built-in
  // choice with its own slots: the keys that still hold those values go too.
  if (!from && profile.set === CONCURRENCY_SET) {
    const n = readSlots(schema, draft)
    const typed = n ? slotsProfile(schema, n) : null
    if (typed) {
      const mine = resolveProfile(typed, profile.kind)
      from = { ...mine, id: `${typed.id}:held`, settings: Object.fromEntries(Object.entries(mine.settings).filter(([id, want]) => {
        const item = itemById(schema, id)
        return item && want !== null && want !== undefined && String(readItem(draft, item)) === String(want)
      })) }
    }
  }
  if (from && from.id !== profile.id) {
    for (const [id, v] of Object.entries(from.settings)) {
      if (v === null || v === undefined || id in profile.settings) continue
      const item = itemById(schema, id)
      if (item) writeItem(draft, item, undefined)
    }
  }
  applyPreset(schema, draft, profile)
}

/** The value map a profile would give: a copy of the values with it applied. */
export function withProfile(schema, values, profile) {
  const draft = { ...values }
  if (profile) applyProfile(schema, draft, profile)
  return draft
}

// --- a parsed command --------------------------------------------------------------------

function flatten(obj, prefix = '', out = {}) {
  for (const [k, v] of Object.entries(obj || {})) {
    const path = prefix ? `${prefix}.${k}` : k
    if (v !== null && typeof v === 'object' && !Array.isArray(v)) flatten(v, path, out)
    else out[path] = v
  }
  return out
}

/**
 * Writes the answer of POST /api/engines/{engine}/parse-command into a draft.
 * `fields` is a partial model config with YAML keys; `options` are entries,
 * each replacing an entry of the same name. The model file is not written: a
 * command names a file by its own path, so it is returned for the person to
 * confirm when it differs from the model's file.
 */
export function applyParsed(schema, draft, parsed) {
  const byKey = new Map(schema.items.filter(i => i.key).map(i => [i.key, i]))
  let modelFile
  for (const [path, value] of Object.entries(flatten(parsed?.fields))) {
    if (path === MODEL_FILE_KEY) { modelFile = value; continue }
    if (value === undefined || value === null) continue
    const item = byKey.get(path)
    if (item) writeItem(draft, item, value)
    else draft[path] = value
  }
  // Each entry replaces the entry of the same name (any spelling), in place,
  // as the server wrote it: "ubatch:64", "no_op_offload", "-ot:...=CPU".
  for (const entry of listOf(parsed?.options)) {
    const { name } = splitEntry(entry)
    if (!name) continue
    const next = writeEntry(draft.options, optionNames(schema, name), entry)
    if (next) draft.options = next
  }
  return { modelFile: modelFile === undefined || modelFile === '' ? undefined : String(modelFile) }
}

// --- what changed --------------------------------------------------------------------------

const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

/**
 * The accessors of everything the section can change, so a change can be
 * listed and undone one setting at a time: { id, read(values), write(draft, v) }.
 */
export function accessors(schema, before, after) {
  const list = []
  for (const item of schema.items) {
    if (isComposite(item)) continue
    list.push({ id: item.id, item, read: v => readItem(v, item), write: (d, x) => writeItem(d, item, x) })
  }
  for (const c of schema.combined) {
    list.push({ id: c.id, combined: c, read: v => readCombined(schema, v, c), write: (d, x) => writeCombined(schema, d, c, x) })
  }
  if (schema.placement) {
    const names = schema.placement.names
    list.push({
      id: schema.placement.itemId,
      placement: true,
      read: v => readEntry(v.options, names),
      write: (d, x) => { const next = writeEntry(d.options, names, x); if (next) d.options = next; else delete d.options },
    })
  }
  const owned = ownedOptionNames(schema)
  const rawNames = new Set()
  for (const v of [before, after]) for (const e of rawOptions(v.options, owned)) rawNames.add(splitEntry(e).name)
  for (const name of rawNames) {
    list.push({
      id: `options.${name}`,
      read: v => {
        const hit = listOf(v.options).find(e => splitEntry(e).name === name)
        return hit === undefined ? undefined : hit
      },
      write: (d, x) => {
        const rest = listOf(d.options).filter(e => splitEntry(e).name !== name)
        const next = x === undefined ? rest : [...rest, x]
        if (next.length) d.options = next
        else delete d.options
      },
    })
  }
  const covered = new Set(schema.items.filter(i => i.key).map(i => i.key))
  covered.add('options')
  for (const path of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (covered.has(path) || same(before[path], after[path])) continue
    list.push({ id: path, read: v => v[path], write: (d, x) => { if (x === undefined) delete d[path]; else d[path] = x } })
  }
  return list
}

/** The changes between two value maps: [{ id, item, combined, from, to, read, write }]. */
export function describeChanges(schema, before, after) {
  return accessors(schema, before, after)
    .map(a => ({ ...a, from: a.read(before), to: a.read(after) }))
    .filter(c => !same(c.from, c.to))
}

/**
 * Undoes a list of changes on a draft. A setting edited since is left as it
 * is, so an undo never throws away a later edit.
 */
export function undoChanges(draft, changes) {
  for (const c of changes) {
    if (same(c.read(draft), c.to)) c.write(draft, c.from)
  }
}

/**
 * The paths whose value differs between two maps, with the new value
 * (undefined when the key is gone), for the editor's onChange.
 */
export function diffPaths(before, after) {
  const out = []
  for (const path of new Set([...Object.keys(before), ...Object.keys(after)])) {
    if (!same(before[path], after[path])) out.push([path, after[path]])
  }
  return out
}

/** A flat dotted map as a nested model config (for the command preview). */
export function unflatten(flat) {
  const out = {}
  for (const [path, value] of Object.entries(flat || {})) {
    if (value === undefined) continue
    const keys = path.split('.')
    let node = out
    for (let i = 0; i < keys.length - 1; i++) {
      if (!node[keys[i]] || typeof node[keys[i]] !== 'object') node[keys[i]] = {}
      node = node[keys[i]]
    }
    node[keys[keys.length - 1]] = value
  }
  return out
}
