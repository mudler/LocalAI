import test from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

// Ad blockers hide elements by generic cosmetic rules such as .ad-card,
// .ad-section, .ad-tile or [id^="ad-"], on every site. A class or an id of
// the UI that starts with "ad-" can make a whole page disappear for users of
// such an extension (the Add-ons page went blank with uBlock Origin), so no
// class name, id or id prefix of the UI may start with "ad-".

const root = join(dirname(fileURLToPath(import.meta.url)), '../..')
const dirs = ['src', 'packages/ui-kit/src', '../../../addons/internal/uibuild']

function files(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name === 'dist') continue
    const p = join(dir, name)
    if (statSync(p).isDirectory()) out.push(...files(p))
    else if (/\.(jsx?|mjs|tsx?|css)$/.test(name)) out.push(p)
  }
  return out
}

// A class selector, an id selector, or a token in a string or template
// literal (className, id, idPrefix, bodyClass and the like).
const AD_TOKEN = /(^|[\s"'`.#{(])ad-[a-z]/m

test('ad blockers: no class name or id of the UI starts with "ad-"', () => {
  const hits = []
  for (const dir of dirs) {
    for (const file of files(join(root, dir))) {
      const lines = readFileSync(file, 'utf8').split('\n')
      lines.forEach((line, i) => {
        // The old settings anchor is still read so old links keep working.
        if (/legacySectionTarget|#\??ad-section-/.test(line)) return
        if (/^\s*(\/\/|\*|\/\*)/.test(line)) return
        if (AD_TOKEN.test(line)) hits.push(`${relative(root, file)}:${i + 1}: ${line.trim()}`)
      })
    }
  }
  assert.deepEqual(hits, [])
})
