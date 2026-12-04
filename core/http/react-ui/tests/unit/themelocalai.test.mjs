// The LocalAI theme: the CSS is generated from the one source file, the file
// fills the 36 kit roles in both modes, and every pair the kit checks keeps
// its WCAG 2.1 contrast (text 4.5, controls and chart series 3).
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { buildCss, loadTheme, isCurrent } from '../../scripts/gen-theme.mjs'
import { ratio, TEXT, CONTROL } from './theme-pairs.mjs'

const root = join(dirname(fileURLToPath(import.meta.url)), '../..')
const theme = loadTheme()

test('theme: the CSS is generated from the source file', () => {
  assert.ok(isCurrent(), 'packages/ui-kit/themes/localai.css is out of date: run node scripts/gen-theme.mjs')
  const css = readFileSync(join(root, 'packages/ui-kit/themes/localai.css'), 'utf8')
  assert.equal(css, buildCss(theme))
  assert.equal((css.match(/--dk-canvas:/g) || []).length, 3, 'one light and two dark blocks')
})

test('theme: light and dark fill the same 36 roles', () => {
  assert.equal(Object.keys(theme.light).length, 36)
  assert.deepEqual(Object.keys(theme.dark), Object.keys(theme.light))
})

for (const mode of ['light', 'dark']) {
  test(`theme: every kit pair keeps its contrast in ${mode}`, () => {
    const t = theme[mode]
    for (const [fg, bg] of TEXT) assert.ok(ratio(t[fg], t[bg]) >= 4.5, `${mode} ${fg} on ${bg}: ${ratio(t[fg], t[bg]).toFixed(2)}`)
    for (const [fg, bg] of CONTROL) assert.ok(ratio(t[fg], t[bg]) >= 3, `${mode} ${fg} on ${bg}: ${ratio(t[fg], t[bg]).toFixed(2)}`)
  })
}
