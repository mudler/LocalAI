// The page width gate (scripts/page-width-gate.mjs): what each rule finds and
// what it leaves alone.
import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { scanFile, routedPages, SHELLS } from '../../scripts/page-width-gate.mjs'

const root = join(dirname(fileURLToPath(import.meta.url)), '../..')
const rules = (path, src, opts) => scanFile(path, src, opts).map(v => v.rule)

test('a routed page with no frame is flagged, and one with a frame is not', () => {
  const bare = 'export default function A() { return <div className="a-page">x</div> }'
  assert.deepEqual(rules('src/pages/A.jsx', bare, { routed: true }), ['no-frame'])
  assert.deepEqual(rules('src/pages/A.jsx', bare, { routed: false }), [])
  assert.deepEqual(rules('src/pages/A.jsx', '<Page width="wide">x</Page>', { routed: true }), [])
  assert.deepEqual(rules('src/pages/A.jsx', '<AdminPage title="x">x</AdminPage>', { routed: true }), [])
  assert.deepEqual(rules('src/pages/A.jsx', '<div className="page page--medium a-page">x</div>', { routed: true }), [])
})

test('a hyphenated class such as ws-page is not a frame', () => {
  assert.deepEqual(rules('src/pages/A.jsx', '<div className="ws-page page-title">x</div>', { routed: true }), ['no-frame'])
})

test('a shell in SHELLS needs no frame, and each has a reason', () => {
  assert.deepEqual(rules('src/pages/Chat.jsx', '<div className="cx-page" />', { routed: true }), [])
  for (const reason of Object.values(SHELLS)) assert.ok(reason.length > 10)
})

test('a width that is not one of the four, and the removed classes, are flagged', () => {
  assert.deepEqual(rules('src/pages/A.jsx', '<Page width="full">x</Page>'), ['bad-width'])
  assert.deepEqual(rules('src/pages/A.jsx', '<AdminPage width="content" title="t" />'), ['bad-width'])
  assert.deepEqual(rules('src/pages/A.jsx', '<Page width="narrow">x</Page>'), [])
  assert.deepEqual(rules('src/pages/A.jsx', '<div className="page page--full">'), ['bad-width'])
  assert.deepEqual(rules('a/x.css', '.page-pad { padding: 1px }'), ['bad-width'])
})

test('a style sheet outside the kit may not set --page-max', () => {
  assert.deepEqual(rules('src/pages/x.css', '.a { --page-max: 900px; }'), ['own-width'])
  assert.deepEqual(rules('packages/ui-kit/css/kit.css', '.page--wide { --page-max: var(--page-max-wide); }'), [])
  assert.deepEqual(rules('src/pages/x.css', '.a { max-width: var(--page-max-default); }'), [])
})

test('the router names its pages', () => {
  assert.deepEqual(routedPages("const A = lazy(() => import('./pages/Agents'))\nimport Home from './pages/Home'"), ['Agents.jsx', 'Home.jsx'])
})

test('the tree is clean', () => {
  const out = execFileSync('node', ['scripts/page-width-gate.mjs'], { cwd: root, encoding: 'utf8' })
  assert.match(out, /ok/)
})
