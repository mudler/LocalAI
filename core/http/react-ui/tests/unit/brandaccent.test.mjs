// The accent colours of GET /api/branding are the only add-on values that
// reach a style sheet. Whatever colour is given, text stays readable.
import test from 'node:test'
import assert from 'node:assert/strict'
import { loadTheme } from '../../scripts/gen-theme.mjs'
import { accentRoles, brandAccentCss } from '../../src/utils/brandAccent.js'

const theme = loadTheme()
const lum = hex => {
  const [r, g, b] = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255)
    .map(c => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const ratio = (a, b) => {
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}
const channels = ['00', '40', '80', 'c0', 'ff']
const every = channels.flatMap(r => channels.flatMap(g => channels.map(b => `#${r}${g}${b}`)))

for (const mode of ['light', 'dark']) {
  test(`brand accent: any colour keeps 4.5:1 for text in ${mode}`, () => {
    for (const colour of every) {
      const r = accentRoles(colour, mode, theme[mode])
      for (const bg of [theme[mode].canvas, theme[mode].inset, theme[mode].card, theme[mode].hover, r['accent-wash']]) {
        assert.ok(ratio(r['accent-text'], bg) >= 4.5, `${colour} text on ${bg}`)
        assert.ok(ratio(r.accent, bg) >= 4.5, `${colour} accent on ${bg}`)
      }
      assert.ok(ratio(r['on-accent'], r.accent) >= 4.5, `${colour} on-accent`)
    }
  })
}

test('brand accent: a colour that is already readable is kept as it is', () => {
  assert.equal(accentRoles('#106b5c', 'light', theme.light).accent, '#106b5c')
  assert.equal(accentRoles('#4fd1b8', 'dark', theme.dark).accent, '#4fd1b8')
})

test('brand accent: only #rrggbb reaches the style sheet', () => {
  for (const bad of ['', 'red', '#fff', '#000000;}body{display:none}', '#000000\n', 'url(x)', null, 7]) {
    assert.equal(brandAccentCss(bad, bad, theme), '', String(bad))
  }
})

test('brand accent: each mode sets its own block and an unset one keeps the theme', () => {
  const css = brandAccentCss('#106b5c', '', theme)
  assert.match(css, /^:root\[data-theme="light"\] \{[^{}]*--dk-accent: #106b5c;[^{}]*\}$/)
  assert.match(brandAccentCss('', '#4fd1b8', theme), /^:root\[data-theme="dark"\] \{/)
})
