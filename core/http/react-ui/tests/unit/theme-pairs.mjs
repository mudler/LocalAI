// The WCAG ratio and the pairs of roles every theme file must keep: text 4.5,
// controls and chart series 3.
const lum = hex => {
  const [r, g, b] = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map(c => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
export const ratio = (a, b) => {
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

export const TEXT = [['text', 'canvas'], ['text', 'inset'], ['text', 'card'], ['text', 'hover'], ['text', 'accent-wash'],
  ['muted', 'canvas'], ['muted', 'inset'], ['muted', 'card'], ['on-accent', 'accent'],
  ['accent-text', 'canvas'], ['accent-text', 'card'], ['accent-text', 'accent-wash'],
  ['on-ok', 'ok'], ['ok-text', 'canvas'], ['ok-text', 'card'],
  ['on-warn', 'warn'], ['warn-text', 'canvas'], ['warn-text', 'card'],
  ['on-error', 'error'], ['error-text', 'canvas'], ['error-text', 'card'],
  ['ok-text', 'ok-wash'], ['warn-text', 'warn-wash'], ['error-text', 'error-wash'],
  ['muted', 'hover'], ['muted', 'accent-wash'], ['error-text', 'hover'], ['on-inverse', 'inverse']]
export const CONTROL = [['control-edge', 'canvas'], ['control-edge', 'inset'], ['control-edge', 'card'],
  ['accent', 'canvas'], ['accent', 'card'], ['accent', 'inset'], ['ok', 'card'], ['warn', 'card'], ['error', 'card'],
  ...[1, 2, 3, 4, 5, 6].flatMap(k => [[`series-${k}`, 'canvas'], [`series-${k}`, 'card']])]
