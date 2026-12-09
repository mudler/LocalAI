#!/usr/bin/env node
/**
 * Page width gate.
 *
 * Every page has one frame, .page (the kit's Page and the Administration
 * AdminPage draw it), and at most one of four widths: narrow, medium, the
 * default, or wide. The tokens are in src/theme.css and the one place that
 * sets them is packages/ui-kit/css/kit.css. This gate keeps a page from
 * leaving the system again. It has no baseline: the tree is clean.
 *
 * Rules:
 *   no-frame      a page that router.jsx routes to has no Page, AdminPage or
 *                 .page in its file, and is not in SHELLS with a reason
 *   bad-width     a Page or AdminPage width that is not narrow, medium,
 *                 default or wide, or the removed classes page--content,
 *                 page--full and page-pad
 *   own-width     a style sheet other than the kit and the Administration
 *                 frame that sets --page-max
 *
 *   node scripts/page-width-gate.mjs
 */
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative, dirname, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..')
const WIDTHS = ['narrow', 'medium', 'default', 'wide']

// Pages that are not a frame on purpose. Each has a reason.
export const SHELLS = {
  'Chat.jsx': 'the chat shell: a full-height column with its own scroll panes',
  'Workspace.jsx': 'the files explorer: a split view with a docked preview that fills the content column',
  'Login.jsx': 'the sign-in screen: it draws outside the app layout, with no sidebar',
  'ManageRedirect.jsx': 'a redirect: it draws nothing',
}

const FRAME = /<(?:Page|AdminPage)\b|className=(?:"|'|\{`)[^"'`]*(?<![\w-])page(?![\w-])/
const WIDTH_PROP = /<(?:Page|AdminPage)\b[^>]*?\swidth=(?:"([^"]*)"|\{[^}]*\})/gs
const REMOVED = /(?<![\w-])(?:page--content|page--full|page-pad)(?![\w-])/g
const OWN_WIDTH_OK = ['packages/ui-kit/css/kit.css', 'src/components/admin/admin.css']

const lineOf = (src, i) => src.slice(0, i).split('\n').length

/** Pages the router names: ./pages/<Name> in router.jsx. */
export function routedPages(routerSrc) {
  return [...new Set([...routerSrc.matchAll(/\.\/pages\/([A-Za-z0-9]+)/g)].map(m => `${m[1]}.jsx`))]
}

/** Returns [{ rule, line, text }] for one file. `path` is relative to react-ui. */
export function scanFile(path, src, { routed = false } = {}) {
  const out = []
  if (/\.jsx?$/.test(path)) {
    const name = path.split('/').pop()
    if (routed && !SHELLS[name] && !FRAME.test(src)) out.push({ rule: 'no-frame', line: 1, text: 'no Page, AdminPage or .page in a routed page' })
    for (const m of src.matchAll(WIDTH_PROP)) {
      if (m[1] !== undefined && !WIDTHS.includes(m[1])) out.push({ rule: 'bad-width', line: lineOf(src, m.index), text: `width="${m[1]}"` })
    }
    for (const m of src.matchAll(REMOVED)) out.push({ rule: 'bad-width', line: lineOf(src, m.index), text: m[0] })
  } else if (path.endsWith('.css')) {
    const css = src.replace(/\/\*[\s\S]*?\*\//g, m => m.replace(/[^\n]/g, ' '))
    for (const m of css.matchAll(REMOVED)) out.push({ rule: 'bad-width', line: lineOf(css, m.index), text: m[0] })
    if (!OWN_WIDTH_OK.includes(path)) {
      for (const m of css.matchAll(/(?<![\w-])--page-max\s*:/g)) out.push({ rule: 'own-width', line: lineOf(css, m.index), text: '--page-max' })
    }
  }
  return out
}

function walk(dir, out = []) {
  for (const entry of readdirSync(dir)) {
    if (entry === 'node_modules' || entry === 'dist') continue
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) walk(full, out)
    else if (/\.(jsx?|css)$/.test(entry)) out.push(full)
  }
  return out
}

function main() {
  const routed = new Set(routedPages(readFileSync(join(ROOT, 'src/router.jsx'), 'utf8')))
  // The add-ons draw into the same frame, so their sources follow the rules too.
  const dirs = [join(ROOT, 'src'), join(ROOT, 'packages/ui-kit'), join(ROOT, '../../../addons')]
  const bad = []
  for (const f of dirs.flatMap(d => walk(d))) {
    const path = relative(ROOT, f).split(sep).join('/')
    if (/\/(test|tests|dist)\//.test(path) || path.includes('.test.')) continue
    const isPage = path.startsWith('src/pages/') && routed.has(path.slice('src/pages/'.length))
    for (const v of scanFile(path, readFileSync(f, 'utf8'), { routed: isPage })) bad.push({ path, ...v })
  }
  if (!bad.length) { console.log('page-width gate: ok'); return }
  for (const v of bad) console.error(`${v.path}:${v.line}  ${v.rule}  ${v.text}`)
  console.error('\nA page is .page (Page or AdminPage) with one width: narrow, medium, default or wide.')
  console.error('See "Page widths" in src/components/ui/README.md. A shell that is not a frame goes in SHELLS with a reason.')
  process.exit(1)
}

if (process.argv[1] && process.argv[1].endsWith('page-width-gate.mjs')) main()
