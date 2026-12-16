// A JSON Extractor step: it turns text (an agent's answer, the payload of the
// start) into JSON that matches a schema the person defines. It takes one
// text; it gives a typed output for each field of the schema and the whole
// object as "record", the same ports the server derives (nodes/extractor).

export const RECORD = 'record'
export const TYPES = ['text', 'number', 'yesno', 'time', 'list', 'record']
export const ITEMS = ['text', 'number', 'yesno', 'time', 'record']
export const MAX_DEPTH = 4

const holdsRecords = (f) => f.type === 'record' || (f.type === 'list' && f.items === 'record')

/** The typed fields of a schema, as the ports of the step. */
export function schemaFields(schema) {
  return (schema || []).map((f) => {
    const out = { path: f.name, type: f.type || 'text', label: '' }
    if (f.type === 'list') {
      if (f.items === 'record') Object.assign(out, { items: 'record', fields: schemaFields(f.fields) })
      else if (f.items) out.items = f.items
    } else if (f.type === 'record') out.fields = schemaFields(f.fields)
    return out
  })
}

/** What is wrong with a schema, as the server checks it: the codes it returns. */
export function schemaProblems(schema, depth = 1) {
  const out = []
  if (depth > MAX_DEPTH) return [{ code: 'extractor.too_deep' }]
  const seen = new Set()
  for (const f of schema || []) {
    const name = (f.name || '').trim()
    if (!name) out.push({ code: 'extractor.unnamed' })
    else if (name.includes('.')) out.push({ code: 'extractor.bad_name' })
    else if (seen.has(name)) out.push({ code: 'extractor.duplicate' })
    else if (depth === 1 && name === RECORD) out.push({ code: 'extractor.reserved' })
    seen.add(name)
    if (f.enum !== undefined && f.type === 'text' && !f.enum.length) out.push({ code: 'extractor.empty_enum' })
    if (holdsRecords(f)) {
      if (!(f.fields || []).length) out.push({ code: 'extractor.no_fields' })
      out.push(...schemaProblems(f.fields, depth + 1))
    }
  }
  return out
}

export default {
  kind: 'extractor',
  icon: 'code',
  label: 'automations.kinds.extractor',
  create: () => ({ config: { model: '', schema: [{ name: 'title', type: 'text', required: true }], force: true, repair: true } }),
  autoLinks: true,
  dropsStaleLinks: true,
  ports: (step) => {
    const fields = schemaFields(step.config?.schema)
    return { takes: [{ path: 'text', type: 'text', label: '' }], gives: [...fields, { path: RECORD, type: 'record', label: '', fields }] }
  },
  problems: (step) => {
    const c = step.config || {}
    return [...(c.model ? [] : [{ code: 'extractor.no_model' }]), ...((c.schema || []).length ? schemaProblems(c.schema) : [{ code: 'extractor.no_schema' }])]
  },
  // A field the person cleared of its values keeps no empty enum on the server.
  clean: (config) => ({ ...config, schema: cleanSchema(config.schema) }),
  eachable: true,
}

function cleanSchema(schema) {
  return (schema || []).map((f) => {
    const { enum: values, fields, ...rest } = f
    const out = { ...rest, name: (f.name || '').trim() }
    if (f.type === 'text' && values !== undefined) out.enum = values
    if (holdsRecords(f)) out.fields = cleanSchema(fields)
    return out
  })
}
