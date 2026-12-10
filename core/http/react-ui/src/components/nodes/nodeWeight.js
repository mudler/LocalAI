// Routing weight of a node: relative priority, an integer >= 1, default 100.
export const DEFAULT_NODE_WEIGHT = 100

// Returns an error message for a draft weight, or '' when it is valid. Mirrors
// the server: a whole number of at least 1.
export function nodeWeightError(text) {
  const s = String(text ?? '').trim()
  if (s === '') return 'Enter a whole number of 1 or higher'
  if (!/^\d+$/.test(s)) return 'Weight must be a whole number'
  if (parseInt(s, 10) < 1) return 'Weight must be 1 or higher'
  return ''
}
