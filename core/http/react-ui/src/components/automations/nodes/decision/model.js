// A Decision step: a model made for decisions reads one input as JSON (an
// agent's answer, the record of a JSON Extractor) and answers questions about
// it. Each question is an output of its own; "json" is the input with the
// answers merged in, and "details" holds the confidences. The same ports as
// the server derives (nodes/decision).

export const RESERVED = ['input', 'json', 'details']
export const QUESTION_TYPES = ['choice', 'score', 'extract']

const conf = { path: 'confidence', type: 'number', label: '' }
const spans = { path: 'entities', type: 'list', items: 'record', label: '', fields: [
  { path: 'text', type: 'text', label: '' }, { path: 'start', type: 'number', label: '' }, { path: 'end', type: 'number', label: '' }, conf] }

export const newQuestion = (n) => ({ id: n === 1 ? 'route' : `question${n}`, type: 'choice', instructions: '', options: [{ key: '', description: '' }, { key: '', description: '' }] })

/** What is wrong with the questions, as the server checks them. */
export function questionProblems(questions) {
  const out = []
  if (!(questions || []).length) return [{ code: 'decision.no_question' }]
  const seen = new Set()
  for (const q of questions) {
    const id = (q.id || '').trim()
    if (!id || id.includes('.') || id !== q.id) out.push({ code: 'decision.bad_id' })
    else if (RESERVED.includes(id)) out.push({ code: 'decision.reserved' })
    else if (seen.has(id)) out.push({ code: 'decision.duplicate' })
    seen.add(id)
    if (!(q.instructions || '').trim()) out.push({ code: 'decision.no_instructions' })
    if (q.type === 'choice') {
      const keys = (q.options || []).map((o) => (o.key || '').trim())
      if (keys.length < 2) out.push({ code: 'decision.few_options' })
      else if (keys.some((k) => !k) || new Set(keys).size !== keys.length) out.push({ code: 'decision.bad_option' })
    } else if (q.type === 'score') {
      const levels = q.levels || []
      if (levels.length < 2) out.push({ code: 'decision.few_levels' })
      else if (levels.some((l) => !(l || '').trim())) out.push({ code: 'decision.bad_level' })
    }
  }
  return out
}

export default {
  kind: 'decision',
  icon: 'scale',
  label: 'automations.kinds.decision',
  create: () => ({ config: { model: '', questions: [newQuestion(1)] } }),
  autoLinks: true,
  dropsStaleLinks: true,
  ports: (step) => {
    const qs = step.config?.questions || []
    const gives = qs.map((q) => ({ path: q.id, type: q.type === 'score' ? 'number' : 'text', label: '' }))
    const details = qs.map((q) => ({ path: q.id, type: 'record', label: '', fields: q.type === 'extract' ? [conf, spans] : [conf] }))
    return {
      takes: [{ path: 'input', type: 'any', label: '' }],
      gives: [...gives, { path: 'json', type: 'record', label: '' }, { path: 'details', type: 'record', label: '', fields: details }],
    }
  },
  problems: (step) => {
    const c = step.config || {}
    return [...(c.model ? [] : [{ code: 'decision.no_model' }]), ...questionProblems(c.questions)]
  },
  eachable: true,
}
