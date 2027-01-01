// Theme add-ons: the rules of the data (the same as the server's), the CSS
// built from it, the list of the apps answer, the choice in the browser and in
// ui.json, and the fallback when an add-on goes away.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import rules from '../../src/theme/themeRules.json' with { type: 'json' }
import {
  validateTheme, themeCss, swatchCss, addonThemeSheet, themesFromApps, titleOf, resolve, contrast, isAddonThemeId, ADDON_PREFIX,
} from '../../src/theme/addonThemes.js'
import { readAddonThemes } from '../../src/theme/readAddonThemes.js'
import {
  readAddonTheme, writeAddonTheme, uiAddonThemeToApply, readAddonThemeList, writeAddonThemeList,
} from '../../src/utils/theme.js'
import { THEMES } from '../../src/theme/palettes.js'
import { TEXT } from './theme-pairs.mjs'

const read = (p) => readFileSync(new URL(p, import.meta.url), 'utf8')
const HEX = /^#[0-9a-f]{6}$/

const winter = () => ({
  schema: 1,
  title: { en: 'Winter cabin', it: "Baita d'inverno" },
  roles: {
    dark: {
      canvas: '#0d1520', card: '#152131', text: '#e6edf5', muted: '#9fb0c3', accent: '#7fb8ff', 'on-accent': '#06111e',
      inset: '#0a1119', hover: '#1d2d42', 'accent-text': '#a9cfff', 'accent-wash': '#1a3050',
    },
  },
})

// --- the rules are the server's ---------------------------------------------------

test('theme rules: the browser copy is the file the server reads', () => {
  assert.equal(read('../../src/theme/themeRules.json'), read('../../../../../pkg/addons/contract/theme_rules.json'))
})

test('theme rules: the base is the LocalAI theme file and the pairs are the ones every palette keeps', () => {
  for (const mode of ['light', 'dark']) {
    for (const role of rules.roles) assert.equal(rules.base[mode][role], THEMES.localai[mode][role], `${mode} ${role}`)
    for (const role of Object.keys(rules.base[mode])) assert.ok(rules.roles.includes(role), role)
  }
  assert.deepEqual(rules.textPairs, TEXT)
  assert.equal(rules.minTextContrast, 4.5)
  for (const role of rules.required) assert.ok(rules.roles.includes(role), role)
  // The roles that are not #rrggbb never reach a theme.
  for (const role of ['scrim', 'shadow-tint', 'shadow-k']) assert.ok(!rules.roles.includes(role), role)
})

// --- validation: one table, the same cases as the Go table ---------------------------

const edit = (f) => { const t = winter(); f(t); return t }
const CASES = [
  ['a valid theme', (t) => t, null],
  ['a title of one language', (t) => { t.title = 'Winter' }, null],
  ['a light mode only', (t) => { t.roles = { light: { canvas: '#ffffff', card: '#ffffff', text: '#101010', muted: '#404040', accent: '#0a4a99', 'on-accent': '#ffffff', 'accent-text': '#0a4a99', 'accent-wash': '#e0ecfa' } } }, null],
  ['schema 2', (t) => { t.schema = 2 }, 'schema'],
  ['no title', (t) => { delete t.title }, 'title'],
  ['an empty title', (t) => { t.title = { en: ' ' } }, 'title'],
  ['no roles', (t) => { t.roles = {} }, 'at least one mode'],
  ['an unknown mode', (t) => { t.roles.sepia = {} }, 'unknown mode'],
  ['a missing required role', (t) => { delete t.roles.dark.accent }, 'must define the role accent'],
  ['an unknown role', (t) => { t.roles.dark['background-image'] = '#000000' }, 'unknown role'],
  ['a role that is not a colour role', (t) => { t.roles.dark.scrim = '#000000' }, 'unknown role'],
  ['rgba()', (t) => { t.roles.dark.card = 'rgba(0,0,0,1)' }, '#rrggbb'],
  ['var()', (t) => { t.roles.dark.card = 'var(--x)' }, '#rrggbb'],
  ['url()', (t) => { t.roles.dark.card = 'url(http://x)' }, '#rrggbb'],
  ['a short hex', (t) => { t.roles.dark.card = '#fff' }, '#rrggbb'],
  ['an upper-case hex', (t) => { t.roles.dark.card = '#AABBCC' }, '#rrggbb'],
  ['a CSS breakout', (t) => { t.roles.dark.card = '#152131;}body{display:none' }, '#rrggbb'],
  ['a number', (t) => { t.roles.dark.card = 1 }, '#rrggbb'],
  ['a muted text that fails', (t) => { t.roles.dark.muted = '#1a2a3c' }, 'muted on'],
  ['an on-accent that fails', (t) => { t.roles.dark['on-accent'] = '#7fb8fe' }, 'on-accent on accent'],
  ['a card the LocalAI text cannot be read on', (t) => { t.roles.dark.card = '#e6edf5'; t.roles.dark.text = '#eeeeee' }, 'on'],
]
for (const [name, change, want] of CASES) {
  test(`theme validation: ${name}`, () => {
    const out = validateTheme(edit(change))
    if (want === null) assert.deepEqual(out, { ok: true })
    else {
      assert.equal(out.ok, false)
      assert.ok(out.reason.includes(want), `${out.reason} should mention ${want}`)
    }
  })
}

test('theme validation: not an object at all', () => {
  for (const v of [null, undefined, 'x', 7, [], [winter()]]) assert.equal(validateTheme(v).ok, false)
})

test('theme roles: a role left out keeps LocalAI, a mode left out stays LocalAI', () => {
  const colours = resolve(winter(), 'dark')
  assert.equal(colours.canvas, '#0d1520')
  assert.equal(colours.ok, THEMES.localai.dark.ok)
  assert.equal(resolve(winter(), 'light').canvas, THEMES.localai.light.canvas)
  assert.ok(contrast('#000000', '#ffffff') > 20.9)
})

// --- the CSS ----------------------------------------------------------------------

test('theme CSS: one block for each mode the theme defines, only checked colours', () => {
  const css = themeCss('winter-cabin', winter())
  assert.match(css, /^:root\[data-addon-theme="winter-cabin"\]\[data-theme="dark"\] \{/)
  assert.ok(!css.includes('data-theme="light"'))
  assert.match(css, /--dk-canvas: #0d1520;/)
  const values = [...css.matchAll(/--dk-[a-z-]+: ([^;]+);/g)].map((m) => m[1])
  assert.ok(values.length > 0 && values.every((v) => HEX.test(v)), values.join(' '))
  assert.equal(css.split('{').length, 2)
})

test('theme CSS: a theme that does not validate, or an id that is not an id, gives nothing', () => {
  assert.equal(themeCss('winter-cabin', edit((t) => { t.roles.dark.card = '#152131;}body{display:none' })), '')
  assert.equal(themeCss('x"] body{', winter()), '')
  assert.equal(themeCss('Winter', winter()), '')
  assert.equal(swatchCss('winter-cabin', edit((t) => { t.roles.dark.muted = '#1a2a3c' })), '')
})

test('theme CSS: the swatches of a tile cover both modes, a missing mode shows LocalAI', () => {
  const css = swatchCss('winter-cabin', winter())
  assert.match(css, new RegExp(`\\[data-swatch="${ADDON_PREFIX}winter-cabin"\\]\\[data-swatch-mode="dark"\\] \\{ --tp-canvas: #0d1520;`))
  assert.match(css, new RegExp(`data-swatch-mode="light"\\] \\{ --tp-canvas: ${THEMES.localai.light.canvas};`))
})

test('theme CSS: the block of the theme in use, the swatches of all of them', () => {
  const list = [{ id: 'winter-cabin', theme: winter() }, { id: 'other', theme: winter() }]
  const sheet = addonThemeSheet(list, 'winter-cabin')
  assert.equal(sheet.match(/\[data-addon-theme="winter-cabin"\]/g).length, 1)
  assert.ok(!sheet.includes('data-addon-theme="other"'))
  assert.equal(sheet.match(/\[data-swatch="addon:/g).length, 4)
  assert.ok(!addonThemeSheet(list, 'gone').includes('data-addon-theme='), 'a theme that is not listed is not drawn')
  assert.equal(addonThemeSheet([], 'x'), '')
})

// --- the apps answer --------------------------------------------------------------

test('theme list: only turned-on, valid themes with a proper id, sorted by title', () => {
  const bad = edit((t) => { t.roles.dark.muted = '#1a2a3c' })
  const apps = [
    { id: 'zeta', enabled: true, version: '1', theme: { ...winter(), title: 'Zeta' } },
    { id: 'alpha', enabled: true, version: '2', theme: { ...winter(), title: 'Alpha' } },
    { id: 'off', enabled: false, theme: winter() },
    { id: 'broken', enabled: true, theme: bad },
    { id: 'Not An Id', enabled: true, theme: winter() },
    { id: 'plain', enabled: true },
    null,
  ]
  assert.deepEqual(themesFromApps(apps).map((t) => t.id), ['alpha', 'zeta'])
  assert.deepEqual(themesFromApps(undefined), [])
  assert.deepEqual(themesFromApps({}), [])
})

test('theme title: the language of the page, then English, then the first', () => {
  const t = winter()
  assert.equal(titleOf(t, 'it'), "Baita d'inverno")
  assert.equal(titleOf(t, 'it-CH'), "Baita d'inverno")
  assert.equal(titleOf(t, 'de'), 'Winter cabin')
  assert.equal(titleOf({ title: { fr: 'Hiver' } }, 'de'), 'Hiver')
  assert.equal(titleOf({ title: 'Plain' }, 'de'), 'Plain')
  assert.equal(titleOf({}, 'de'), '')
})

const res = (status, body) => ({ status, ok: status >= 200 && status < 300, json: async () => body })

test('theme read: a good answer lists the themes', async () => {
  const out = await readAddonThemes({ fetchImpl: async () => res(200, { apps: [{ id: 'a', enabled: true, theme: winter() }] }) })
  assert.deepEqual(out.list.map((t) => t.id), ['a'])
})

test('theme read: add-ons off or not for this person empties the list, other failures keep it', async () => {
  for (const status of [401, 403, 404, 503]) {
    assert.deepEqual(await readAddonThemes({ fetchImpl: async () => res(status, {}) }), { list: [], gone: true }, String(status))
  }
  assert.deepEqual(await readAddonThemes({ fetchImpl: async () => res(500, {}) }), { failed: true })
  assert.deepEqual(await readAddonThemes({ fetchImpl: async () => { throw new Error('offline') } }), { failed: true })
  assert.deepEqual(await readAddonThemes({ fetchImpl: async () => ({ status: 200, ok: true, json: async () => { throw new Error('x') } }) }), { failed: true })
})

// --- the choice -------------------------------------------------------------------

const memory = (seed = {}) => {
  const m = new Map(Object.entries(seed))
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => { m.set(k, String(v)) }, removeItem: (k) => { m.delete(k) } }
}

test('theme choice: kept per account, a new account starts from what was shown, junk reads as none', () => {
  const s = memory()
  assert.equal(readAddonTheme('alice', s), '')
  writeAddonTheme('alice', 'winter-cabin', s)
  writeAddonTheme('bob', '', s)
  assert.equal(readAddonTheme('alice', s), 'winter-cabin')
  assert.equal(readAddonTheme('bob', s), '')
  assert.equal(readAddonTheme('carol', s), '', 'the last write was bob, who chose none')
  writeAddonTheme('alice', 'Bad Id', s)
  assert.equal(readAddonTheme('alice', s), 'winter-cabin', 'an id that is not one is never stored')
  assert.equal(readAddonTheme('', memory({ 'localai.addon-theme': '"><script>' })), '')
})

test('theme choice: the bundled palette stays when the choice is cleared', async () => {
  const { readPalette, writePalette } = await import('../../src/utils/theme.js')
  const s = memory()
  writePalette('alice', 'nord', s)
  writeAddonTheme('alice', 'winter-cabin', s)
  writeAddonTheme('alice', '', s)
  assert.equal(readPalette('alice', s), 'nord')
  assert.equal(readAddonTheme('alice', s), '')
})

test('theme list cache: read back through the same checks', () => {
  const s = memory()
  const list = themesFromApps([{ id: 'winter-cabin', enabled: true, version: '1.0.0', theme: winter() }])
  writeAddonThemeList('alice', list, s)
  assert.deepEqual(readAddonThemeList('alice', s), list)
  // A copy that was edited by hand is checked again.
  const raw = JSON.parse(s.getItem('localai.addon-themes:alice'))
  raw[0].theme.roles.dark.card = '#152131;}body{display:none'
  s.setItem('localai.addon-themes:alice', JSON.stringify(raw))
  assert.deepEqual(readAddonThemeList('alice', s), [])
  s.setItem('localai.addon-themes:alice', '{not json')
  assert.deepEqual(readAddonThemeList('alice', s), [])
})

test('appearance sync: the add-on theme of ui.json applies only when it differs, and clears with an empty value', () => {
  let applied
  const calls = []
  for (const v of [undefined, 'winter-cabin', 'winter-cabin', undefined, 'winter-cabin', '', '', 'Bad Id', 7, 'winter-cabin']) {
    const change = uiAddonThemeToApply(applied, v)
    if (change !== null) { applied = change; calls.push(change) }
  }
  assert.deepEqual(calls, ['winter-cabin', '', 'winter-cabin'])
})

test('theme ids: the grammar of the server', () => {
  for (const ok of ['a', 'winter-cabin', 'a1', 'x'.repeat(64)]) assert.ok(isAddonThemeId(ok), ok)
  for (const no of ['', 'A', '1a', 'a b', 'a"b', 'x'.repeat(65), 'a_b', null, 5]) assert.ok(!isAddonThemeId(no), String(no))
})

// --- ui.json ---------------------------------------------------------------------

test('the schema of ui.json holds the choice, with the id grammar and a widget that draws nothing itself', () => {
  const schema = JSON.parse(read('../../../../services/studio/builtinskills/tree/localai-workspace/schemas/ui.schema.json'))
  const p = schema.properties.addonTheme
  assert.equal(p.type, 'string')
  assert.equal(p['x-ui'].widget, 'addonTheme')
  const re = new RegExp(p.pattern)
  for (const ok of ['', 'winter-cabin']) assert.ok(re.test(ok), ok)
  for (const no of ['Winter', 'a b', '"><x', 'x'.repeat(65)]) assert.ok(!re.test(no), no)
  // The bundled palette list is unchanged: the palette is the fallback.
  assert.ok(schema.properties.palette.enum.includes('localai'))
})
