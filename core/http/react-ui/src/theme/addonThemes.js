// Theme add-ons: validated colour data from an installed add-on of kind
// "theme", turned into one style block and a list for the Appearance picker.
// Pure: no browser globals and no React, so node runs it.
//
// The rules are the ones of the server (pkg/addons/contract/theme.go reads
// the same themeRules.json; tests/unit/addonthemes.test.mjs keeps the two
// copies equal). The browser validates again and never trusts the list: a
// theme that does not pass is not listed and not drawn.
//
// A theme sets colour roles by name (the --dk-* roles of the host), as
// #rrggbb. A role it leaves out keeps the LocalAI colour of that mode. There
// is no selector, no url() and no script in the data, and the CSS is built
// here from the checked values only.

import rules from './themeRules.json' with { type: 'json' }

export const THEME_SCHEMA = 1
export const MODES = Object.freeze(['light', 'dark'])
// The prefix of a swatch and of a picker value, so an id never meets a
// bundled palette id.
export const ADDON_PREFIX = 'addon:'

const HEX = /^#[0-9a-f]{6}$/
const ID = /^[a-z][a-z0-9-]{0,63}$/
const MAX_TEXT = 200

export const isAddonThemeId = (v) => typeof v === 'string' && ID.test(v)

function luminance(hex) {
  const n = parseInt(hex.slice(1), 16)
  const ch = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((c) => {
    const s = c / 255
    return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2]
}

export function contrast(a, b) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

// resolve gives the colours of one mode: LocalAI's roles with the theme's on
// top.
export function resolve(theme, mode) {
  return { ...rules.base[mode], ...(theme?.roles?.[mode] || {}) }
}

const plainText = (v) => typeof v === 'string' && v.trim() !== '' && v.length <= MAX_TEXT

// title is the text of the theme in a language, or in English, or the first.
export function titleOf(data, language) {
  const t = data?.title
  if (typeof t === 'string') return t
  if (!t || typeof t !== 'object') return ''
  return t[language] || t[String(language || '').split('-')[0]] || t.en || Object.values(t)[0] || ''
}

// validateTheme checks the data of a theme as the server does: the schema,
// the role names, the colour grammar and the contrast of every text pair of
// the resolved colours. It answers {ok: true} or {ok: false, reason}.
export function validateTheme(data) {
  const no = (reason) => ({ ok: false, reason })
  if (!data || typeof data !== 'object' || Array.isArray(data)) return no('theme: not an object')
  if (data.schema !== THEME_SCHEMA) return no(`theme: schema must be ${THEME_SCHEMA}`)
  const title = data.title
  if (!(plainText(title) || (title && typeof title === 'object' && !Array.isArray(title)
    && Object.keys(title).length > 0 && Object.values(title).every(plainText)))) return no('theme: invalid title')
  if (data.description != null && !(plainText(data.description) || (typeof data.description === 'object'
    && Object.values(data.description).every(plainText)))) return no('theme: invalid description')
  const roles = data.roles
  if (!roles || typeof roles !== 'object' || Array.isArray(roles) || Object.keys(roles).length === 0) return no('theme: define the roles of at least one mode')
  for (const mode of Object.keys(roles).sort()) {
    const set = roles[mode]
    if (!MODES.includes(mode)) return no(`theme: unknown mode ${mode}`)
    if (!set || typeof set !== 'object' || Array.isArray(set)) return no(`theme: mode ${mode} is not an object`)
    for (const r of rules.required) if (!(r in set)) return no(`theme: mode ${mode} must define the role ${r}`)
    for (const r of Object.keys(set).sort()) {
      if (!rules.roles.includes(r)) return no(`theme: mode ${mode}: unknown role ${r}`)
      if (typeof set[r] !== 'string' || !HEX.test(set[r])) return no(`theme: mode ${mode}: role ${r} must be a lower-case #rrggbb colour`)
    }
    const colours = resolve(data, mode)
    for (const [fg, bg] of rules.textPairs) {
      const c = contrast(colours[fg], colours[bg])
      if (c < rules.minTextContrast) return no(`theme: mode ${mode}: ${fg} on ${bg} has a contrast of ${c.toFixed(2)}, below ${rules.minTextContrast}`)
    }
  }
  return { ok: true }
}

// themesFromApps lists the themes of the apps list that are turned on and
// valid, sorted by title. Nothing else of an app is read. The title shown is
// the one of the language of the page (see titleOf); the list keeps the data.
export function themesFromApps(apps) {
  const out = []
  for (const app of Array.isArray(apps) ? apps : []) {
    if (!app || app.enabled !== true || !isAddonThemeId(app.id) || !app.theme) continue
    if (!validateTheme(app.theme).ok) continue
    out.push({
      id: app.id,
      version: typeof app.version === 'string' ? app.version : '',
      theme: app.theme,
    })
  }
  const key = (t) => titleOf(t.theme, 'en') || t.id
  return out.sort((a, b) => key(a).localeCompare(key(b)) || a.id.localeCompare(b.id))
}

// The selector of a theme block. The page carries data-addon-theme=<id>
// beside data-theme, so a block applies in one mode of one theme.
const block = (selector, map) => `${selector} {\n${Object.entries(map).map(([k, v]) => `  --dk-${k}: ${v};`).join('\n')}\n}`

// themeCss is the CSS of one theme: a block for each mode it defines, with
// the roles it sets. The values were checked by validateTheme; a theme that
// fails gives an empty string, never a partial block.
export function themeCss(id, theme) {
  if (!isAddonThemeId(id) || !validateTheme(theme).ok) return ''
  return MODES.filter((m) => theme.roles[m]).map((m) =>
    block(`:root[data-addon-theme="${id}"][data-theme="${m}"]`, Object.fromEntries(Object.keys(theme.roles[m]).sort().map((k) => [k, theme.roles[m][k]])))).join('\n\n')
}

// The colours a preview tile draws with (the SWATCH roles of gen-theme.mjs).
const SWATCH = ['canvas', 'inset', 'card', 'text', 'muted', 'edge', 'accent', 'on-accent', 'ok', 'warn', 'error']

// swatchCss gives the preview tile of a theme its colours, in both modes
// (a mode the theme leaves out shows LocalAI, as the page does).
export function swatchCss(id, theme) {
  if (!isAddonThemeId(id) || !validateTheme(theme).ok) return ''
  return MODES.map((m) => {
    const colours = resolve(theme, m)
    return `[data-swatch="${ADDON_PREFIX}${id}"][data-swatch-mode="${m}"] { ${SWATCH.map((k) => `--tp-${k}: ${colours[k]};`).join(' ')} }`
  }).join('\n')
}

// addonThemeSheet is the whole style element: the block of the theme in use
// (when it is listed) and the swatches of every listed theme.
export function addonThemeSheet(list, activeId) {
  const parts = []
  const active = list.find((t) => t.id === activeId)
  if (active) parts.push(themeCss(active.id, active.theme))
  for (const t of list) parts.push(swatchCss(t.id, t.theme))
  return parts.filter(Boolean).join('\n\n')
}

// paletteRoles are the colours of the page in a mode for the theme in use,
// for code that checks contrast (an accent).
export const themeRoles = (theme, mode) => resolve(theme, mode === 'light' ? 'light' : 'dark')
