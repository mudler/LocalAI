// The colour palettes a person can pick, apart from the light or dark mode.
// Pure: no browser globals and no React, so node runs it. The colours of each
// one are in src/theme/theme-<id>.json; the schema of ui.json and the first
// paint script of index.html list the same ids (tests/unit/palettes.test.mjs
// keeps the four in step).

export const DEFAULT_PALETTE = 'localai'

// In the order the picker shows them.
export const PALETTE_IDS = Object.freeze([
  'localai', 'graphite', 'paper', 'black', 'high-contrast', 'terminal',
  'dusk', 'neon', 'nord', 'dracula', 'solarized',
])

export const isPalette = (v) => PALETTE_IDS.includes(v)

// An unknown id, from an older or newer build or a hand edit, shows LocalAI.
export const normalizePalette = (v) => (isPalette(v) ? v : DEFAULT_PALETTE)
