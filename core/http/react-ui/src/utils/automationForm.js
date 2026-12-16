// Pure helpers of the automation wizard: the fields a start gives, the typed
// "Only when" conditions and the help for who calls a webhook. No React, so a
// node test drives them.

export const FIELD_TYPES = ['text', 'number', 'time', 'yesno', 'list', 'record']
export const CALLERS = ['repohook', 'bearer', 'signed']
export const MIN_SECRET = 16

const OPS = {
  text: ['is', 'is_not', 'contains', 'starts_with', 'matches'],
  number: ['eq', 'ne', 'gt', 'ge', 'lt', 'le'],
  yesno: ['is_yes', 'is_no'],
  time: ['before', 'after', 'within_last', 'within_next'],
  list: ['is', 'contains', 'starts_with', 'matches', 'empty'],
  record: [],
}
const NO_VALUE = ['exists', 'not_exists', 'is_yes', 'is_no', 'empty']

// A list of numbers, times or yes/no takes the operators of its items, as the
// server checks; a list of texts, or of anything, keeps the text ones.
export function opsFor(type, items) {
  const own = type === 'list' && ['number', 'time', 'yesno'].includes(items) ? [...OPS[items], 'empty'] : OPS[type] || OPS.text
  return [...own, 'exists', 'not_exists']
}

export function needsValue(op) {
  return !NO_VALUE.includes(op)
}

export function typeOf(v) {
  if (typeof v === 'number') return 'number'
  if (typeof v === 'boolean') return 'yesno'
  if (Array.isArray(v)) return 'list'
  if (v && typeof v === 'object') return 'record'
  if (typeof v === 'string' && /^\d{4}-\d{2}-\d{2}T/.test(v)) return 'time'
  return 'text'
}

const show = (v) => (v === undefined || v === null ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v))

/** The fields of a received object: a record gives the fields inside it. */
export function sampleFields(obj, prefix = '') {
  return Object.entries(obj || {}).flatMap(([key, v]) => {
    const path = prefix ? `${prefix}.${key}` : key
    if (typeOf(v) === 'record' && Object.keys(v).length > 0) return sampleFields(v, path)
    return [{ path, type: typeOf(v), example: show(v) }]
  })
}

/** Reads a pasted sample: { fields } or { error: 'json' | 'object' }. */
export function readSample(text) {
  let v
  try {
    v = JSON.parse(text)
  } catch {
    return { error: 'json' }
  }
  if (!v || typeof v !== 'object' || Array.isArray(v) || Object.keys(v).length === 0) return { error: 'object' }
  return { fields: sampleFields(v), sample: v }
}

/** The fields of a catalog start, records opened, with their words and examples. */
export function catalogFields(list, prefix = '', words = '') {
  return (list || []).flatMap((f) => {
    const path = prefix ? `${prefix}.${f.path}` : f.path
    const label = [words, f.label].filter(Boolean).join(' › ')
    if (f.type === 'record' && f.fields?.length) return catalogFields(f.fields, path, label)
    return [{ path, type: f.type, items: f.items, label, example: show(f.example) }]
  })
}

/** The body fields of a request: what the person typed, empty paths left out. */
export function fieldsPayload(fields) {
  return fields.filter((f) => f.path.trim()).map((f) => ({ path: f.path.trim(), type: f.type, required: f.required || undefined }))
}

/**
 * The rows of the condition editor for stored conditions. Each row keeps the
 * stored condition as saved, so what the editor has no control for (every,
 * cmp, the type of a field it does not know) survives an edit of any row.
 */
export function conditionsToForm(when, id) {
  return (when || []).map((c, i) => ({ id: `${id}-${i}`, path: c.path || '', op: c.op || 'is', value: c.value ?? '', ignoreCase: !!c.ignore_case, saved: c }))
}

/**
 * The conditions of a request, each with the type of its field. draft keeps
 * the rows that name no field yet, as an editor needs while a person types.
 * A row on the field it was saved with keeps the saved settings that the
 * editor does not show; a row moved to another field starts afresh.
 */
export function conditionsPayload(conditions, fields, { draft = false } = {}) {
  return conditions.filter((c) => draft || c.path.trim()).map((c) => {
    const f = fields.find((x) => x.path === c.path)
    const saved = c.saved?.path === c.path ? c.saved : {}
    const type = f ? f.type : saved.type
    const items = f ? (type === 'list' && f.items && f.items !== 'record' ? f.items : undefined) : saved.items
    return {
      path: draft ? c.path : c.path.trim(), type: type || undefined, items: items || undefined,
      op: c.op, value: needsValue(c.op) ? c.value : undefined, ignore_case: c.ignoreCase || undefined,
      every: saved.every || undefined, cmp: c.op === 'count' ? saved.cmp : undefined,
    }
  })
}

/**
 * What a pattern does with the sample value, for the hint under it. The server
 * checks the pattern with RE2 when it saves; this is only a preview.
 */
export function patternVerdict(pattern, ignoreCase, example) {
  if (!pattern) return { key: 'empty' }
  // RE2 has no lookaround and no back references.
  if (/\(\?<?[=!]|\\[1-9]/.test(pattern)) return { key: 'unsupported' }
  let p = pattern
  let flags = ignoreCase ? 'i' : ''
  if (p.startsWith('(?i)')) { p = p.slice(4); flags = 'i' }
  let re
  try {
    re = new RegExp(p, flags)
  } catch {
    return { key: 'invalid' }
  }
  if (!example) return { key: 'noSample' }
  return { key: re.test(example) ? 'matches' : 'noMatch' }
}

/** A host that a service on the public internet cannot reach. */
export function looksLocal(origin) {
  let host
  try {
    host = new URL(origin).hostname
  } catch {
    return false
  }
  if (host === 'localhost' || host === '[::1]' || !host.includes('.') && !host.startsWith('[')) return true
  if (/^(127|10)\.|^192\.168\.|^169\.254\.|^172\.(1[6-9]|2\d|3[01])\./.test(host)) return true
  return /\.(local|lan|home|internal)$/i.test(host)
}

const quote = (v) => `'${String(v).replace(/'/g, "'\\''")}'`

/** The example call of a caller that sends a bearer secret or signs with a timestamp. */
export function callExample(who, url, secret, sample) {
  const body = JSON.stringify(sample && Object.keys(sample).length ? sample : { kind: 'visit' })
  if (who === 'bearer') {
    return [`curl -X POST ${quote(url)}`, `  -H ${quote(`Authorization: Bearer ${secret}`)}`, "  -H 'Content-Type: application/json'", `  -d ${quote(body)}`].join(' \\\n')
  }
  return [
    `SECRET=${quote(secret)}`,
    'TS=$(date +%s)',
    `BODY=${quote(body)}`,
    "SIG=$(printf '%s.%s' \"$TS\" \"$BODY\" |",
    "  openssl dgst -sha256 -hmac \"$SECRET\" | sed 's/^.* //')",
    `curl -X POST ${quote(url)} \\`,
    '  -H "X-Webhook-Timestamp: $TS" \\',
    '  -H "X-Webhook-Signature-V2: sha256=$SIG" \\',
    "  -H 'Content-Type: application/json' \\",
    '  -d "$BODY"',
  ].join('\n')
}

