// The palettes: every theme file fills every role in both modes and keeps its
// contrast, the lists of ids agree, the browser keeps the choice, and ui.json
// applies a palette once.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { readFileSync } from 'node:fs'
import { buildPalettesCss, loadPalettes, loadTheme, isCurrent } from '../../scripts/gen-theme.mjs'
import { PALETTE_IDS, DEFAULT_PALETTE, normalizePalette } from '../../src/utils/palette.js'
import { readPalette, writePalette, uiPaletteToApply } from '../../src/utils/theme.js'
import { brandAccentCss, accentRoles } from '../../src/utils/brandAccent.js'
import { THEMES } from '../../src/theme/palettes.js'
import { ratio, TEXT, CONTROL } from './theme-pairs.mjs'

const palettes = loadPalettes()
const roles = Object.keys(loadTheme().light)
const MODES = ['light', 'dark']
const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8')

// color-mix(in srgb, a share, b)
const mix = (a, b, share) => '#' + [1, 3, 5]
  .map((i) => Math.round(parseInt(a.slice(i, i + 2), 16) * share + parseInt(b.slice(i, i + 2), 16) * (1 - share)).toString(16).padStart(2, '0'))
  .join('')

const atLeast = (min, fg, bg, label) => assert.ok(ratio(fg, bg) >= min, `${label}: ${ratio(fg, bg).toFixed(2)} < ${min}`)

test('palettes: one theme file for each id, and the app reads the same files', () => {
  assert.deepEqual(Object.keys(THEMES), [...PALETTE_IDS])
  for (const id of PALETTE_IDS) assert.deepEqual(THEMES[id], palettes[id], id)
})

test('palettes: the CSS is generated, one block per palette and mode', () => {
  assert.ok(isCurrent(), 'run node scripts/gen-theme.mjs')
  const css = read('../../packages/ui-kit/themes/palettes.css')
  assert.equal(css, buildPalettesCss(palettes))
  for (const id of PALETTE_IDS) {
    for (const mode of MODES) {
      const own = css.includes(`:root[data-palette="${id}"][data-theme="${mode}"] {`)
      assert.equal(own, id !== DEFAULT_PALETTE, `${id} ${mode}: LocalAI lives in localai.css only`)
      assert.ok(css.includes(`[data-swatch="${id}"][data-swatch-mode="${mode}"]`), `${id} ${mode} swatch`)
    }
  }
  assert.ok(!css.includes('prefers-color-scheme'), 'the OS fallback stays for LocalAI only')
})

test('palettes: every palette has all the roles in both modes', () => {
  for (const [id, theme] of Object.entries(palettes)) {
    for (const mode of MODES) {
      assert.deepEqual(Object.keys(theme[mode]).sort(), [...roles].sort(), `${id} ${mode}`)
      for (const [role, value] of Object.entries(theme[mode])) {
        if (role === 'scrim') assert.match(value, /^rgb\(/, `${id} ${mode} ${role}`)
        else if (role === 'shadow-tint') assert.match(value, /^\d+ \d+ \d+$/, `${id} ${mode} ${role}`)
        else if (role === 'shadow-k') assert.match(value, /^[\d.]+$/, `${id} ${mode} ${role}`)
        else assert.match(value, /^#[0-9a-f]{6}$/, `${id} ${mode} ${role}`)
      }
    }
  }
})

for (const [id, theme] of Object.entries(palettes)) {
  test(`palettes: ${id} keeps its contrast in both modes`, () => {
    for (const mode of MODES) {
      const t = theme[mode]
      const at = `${id} ${mode}`
      for (const [fg, bg] of TEXT) atLeast(4.5, t[fg], t[bg], `${at} ${fg} on ${bg}`)
      for (const [fg, bg] of CONTROL) atLeast(3, t[fg], t[bg], `${at} ${fg} on ${bg}`)
      // Code in a block and in the editor, and log streams.
      for (const fg of ['accent-text', 'ok-text', 'warn-text', 'error-text', 'series-1', 'series-2', 'series-3', 'series-4']) {
        atLeast(4.5, t[fg], t.inset, `${at} ${fg} on inset`)
      }
      // The hover and press of a filled accent control (src/theme.css).
      atLeast(4.5, t['on-accent'], mix(t.accent, t.text, 0.76), `${at} on-accent on the pressed accent`)
      if (mode === 'dark') {
        // The surface ladder of dark: raised, float and elevated surfaces are
        // the card with a little text colour (src/theme.css).
        for (const share of [0.95, 0.91, 0.88]) {
          for (const fg of ['text', 'muted', 'accent-text', 'error-text']) {
            atLeast(4.5, t[fg], mix(t.card, t.text, share), `${at} ${fg} on card ${share}`)
          }
        }
        // The button edge of dark (--ctl-edge-dark).
        const edge = mix(t['control-edge'], t.edge, 0.7)
        atLeast(3, edge, t.canvas, `${at} button edge on canvas`)
        atLeast(3, edge, t.card, `${at} button edge on card`)
      }
      if (theme.brandAi) {
        for (const bg of ['canvas', 'inset', 'card']) atLeast(4.5, theme.brandAi[mode], t[bg], `${at} brand name on ${bg}`)
      }
    }
  })
}

test('palettes: the branding accent is adjusted to each palette and applies on it', () => {
  const { [DEFAULT_PALETTE]: base, ...others } = palettes
  const css = brandAccentCss('#ff8800', '#335599', base, others)
  assert.equal(css.split('\n').length, PALETTE_IDS.length * 2)
  assert.ok(css.includes(':root[data-theme="dark"] {'))
  assert.ok(css.includes(':root[data-palette="nord"][data-theme="light"] {'))
  for (const [id, theme] of Object.entries(palettes)) {
    for (const mode of MODES) {
      for (const colour of ['#000000', '#ffffff', '#ff8800', '#335599']) {
        const r = accentRoles(colour, mode, theme[mode])
        for (const bg of ['canvas', 'inset', 'card', 'hover']) atLeast(4.5, r.accent, theme[mode][bg], `${id} ${mode} ${colour} on ${bg}`)
        atLeast(4.5, r['on-accent'], r.accent, `${id} ${mode} ${colour} label`)
      }
    }
  }
})

test('palettes: the schema of ui.json and the first paint list the same ids', () => {
  const schema = JSON.parse(read('../../../../services/studio/builtinskills/tree/localai-workspace/schemas/ui.schema.json'))
  assert.deepEqual(schema.properties.palette.enum, [...PALETTE_IDS])
  const list = /var palettes = \[([^\]]*)\]/.exec(read('../../index.html'))[1]
  assert.deepEqual(list.split(',').map((s) => s.trim().slice(1, -1)), [...PALETTE_IDS])
  const en = JSON.parse(read('../../public/locales/en/workspace.json'))
  assert.deepEqual(Object.keys(en.wellKnown.fields.ui.palette.options).sort(), [...PALETTE_IDS].sort())
})

// --- the first paint ----------------------------------------------------------

function firstPaint(stored) {
  const attrs = {}
  const script = /<script>([\s\S]*?)<\/script>/.exec(read('../../index.html'))[1]
  vm.runInNewContext(script, {
    localStorage: { getItem: (k) => { if (!stored) throw new Error('blocked'); return stored[k] ?? null } },
    document: { documentElement: { setAttribute: (k, v) => { attrs[k] = v } } },
  })
  return attrs
}

test('first paint: the palette last shown, and LocalAI for none, an unknown one or no storage', () => {
  assert.deepEqual(firstPaint({ 'localai.palette': 'nord', 'localai.theme': 'light' }), { 'data-theme': 'light', 'data-palette': 'nord' })
  assert.equal(firstPaint({})['data-palette'], 'localai')
  assert.equal(firstPaint({ 'localai.palette': 'sepia' })['data-palette'], 'localai')
  assert.deepEqual(firstPaint(null), { 'data-theme': 'dark', 'data-palette': 'localai' })
})

// --- the browser copy ---------------------------------------------------------

const memory = (seed = {}) => {
  const m = new Map(Object.entries(seed))
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => { m.set(k, String(v)) },
    removeItem: (k) => { m.delete(k) },
  }
}

test('palette storage: a fresh browser is LocalAI, and an unknown id falls back', () => {
  assert.equal(readPalette('', memory()), 'localai')
  assert.equal(readPalette('', memory({ 'localai.palette': 'sepia' })), 'localai')
  assert.equal(readPalette('alice', memory({ 'localai.palette:alice': 'sepia', 'localai.palette': 'nord' })), 'localai')
  assert.equal(normalizePalette(undefined), 'localai')
})

test('palette storage: each account keeps its own, a new one starts from what was shown', () => {
  const s = memory()
  writePalette('alice', 'nord', s)
  writePalette('bob', 'paper', s)
  assert.equal(readPalette('alice', s), 'nord')
  assert.equal(readPalette('bob', s), 'paper')
  assert.equal(readPalette('carol', s), 'paper')
  assert.equal(s.getItem('localai.palette'), 'paper', 'the first-paint copy follows the last write')
  writePalette('alice', 'sepia', s)
  assert.equal(readPalette('alice', s), 'nord', 'an unknown palette is never stored')
})

test('appearance sync: a palette of ui.json applies only when it differs from the last one', () => {
  let applied
  const calls = []
  for (const palette of [undefined, 'nord', 'nord', undefined, 'nord', 'dusk', 'sepia', 'sepia', '', 7]) {
    const change = uiPaletteToApply(applied, palette)
    if (change) { applied = change; calls.push(change) }
  }
  assert.deepEqual(calls, ['nord', 'dusk', 'localai'])
})
