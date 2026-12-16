// The requests of automations that wait for a person, as the Inbox shows them.
// Pure helpers, so the unit tests read them without a browser.

// fieldsOf turns the inputs of a step (or the arguments of an agent's call)
// into the rows of the edit form: a text is edited as text, anything else as
// JSON. The order is the order of the object.
export function fieldsOf(inputs) {
  if (!inputs || typeof inputs !== 'object' || Array.isArray(inputs)) return []
  return Object.entries(inputs).map(([key, value]) => (
    typeof value === 'string'
      ? { key, json: false, text: value }
      : { key, json: true, text: JSON.stringify(value, null, 2) }
  ))
}

// editedOf reads the edit form back. It gives undefined when nothing changed,
// so an approval without edits sends no body, and { error: key } for a JSON
// row that does not parse.
export function editedOf(fields, inputs) {
  const out = {}
  let changed = false
  for (const f of fields) {
    let value = f.text
    if (f.json) {
      try {
        value = JSON.parse(f.text)
      } catch {
        return { error: f.key }
      }
    }
    out[f.key] = value
    if (JSON.stringify(value) !== JSON.stringify(inputs?.[f.key])) changed = true
  }
  return { edited: changed ? out : undefined }
}

// titleOf is what the request is about: the step's title, else the tool the
// agent wants to call, else the step's id.
export function titleOf(a) {
  return a.step_title || a.tool || a.step_id || ''
}

// sortApprovals puts the requests one can answer first, then the oldest first.
export function sortApprovals(list) {
  return [...(list || [])].sort((x, y) => (
    (x.can_answer === y.can_answer ? 0 : x.can_answer ? -1 : 1) || String(x.created).localeCompare(String(y.created))
  ))
}
