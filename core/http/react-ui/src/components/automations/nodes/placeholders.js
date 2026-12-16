// The {name} placeholders of a text: each is a text input of its step, as
// the server reads them. No React, so a node test drives it.
const PLACEHOLDER = /\{([A-Za-z_][A-Za-z0-9_]*)\}/g

/** The names of the placeholders of the texts, each once, in order. */
export function placeholders(...texts) {
  const seen = new Set()
  for (const text of texts) for (const m of String(text || '').matchAll(PLACEHOLDER)) seen.add(m[1])
  return [...seen]
}

/** The placeholders of the texts as text inputs that the step does not take yet. */
export function placeholderInputs(have, ...texts) {
  return placeholders(...texts).filter((n) => !have.some((f) => f.path === n)).map((path) => ({ path, type: 'text', placeholder: true }))
}
