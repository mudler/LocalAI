import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'

import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<!doctype html><body></body>', { url: 'http://localhost/' })
globalThis.window = dom.window
globalThis.document = dom.window.document
globalThis.IS_REACT_ACT_ENVIRONMENT = true
globalThis.requestAnimationFrame = (f) => setTimeout(f, 0)
globalThis.cancelAnimationFrame = (id) => clearTimeout(id)
const { createRoot } = await import('react-dom/client')

// t shows the key and its values, so a test reads which words a control uses.
const server = await jsxServer({
  'react-i18next': `export const useTranslation = () => ({ t: (k, v = {}) => (Object.keys(v).length ? k + JSON.stringify(v) : k), i18n: { language: 'en' } }); export const Trans = () => null`,
  '../../context/AuthContext': 'export const useAuth = () => ({ isAdmin: false })',
  '../../hooks/useSwarm': 'export const usePhone = () => false',
  'react-router-dom': "import React from 'react'; export const Link = ({ to, children, ...p }) => React.createElement('a', { href: to, ...p }, children)",
  '../ui': `
    import React from 'react'
    export const Button = ({ children, onClick, icon, variant, size, ...p }) => React.createElement('button', { onClick, ...p }, children)
    export const SidePane = ({ children }) => React.createElement('div', null, children)`,
})
test.after(() => server.close())
const { default: PrivacyControl } = await server.ssrLoadModule('/src/components/chat/PrivacyControl.jsx')

const REASONS = [{ code: 'web', level: 'tools', subject: 'web', change: 'tools' }]

function Harness({ level, variant = 'icon', onAction }) {
  const [open, setOpen] = React.useState(false)
  return React.createElement(PrivacyControl, { level, variant, reasons: REASONS, open, setOpen, onAction })
}
const mount = async (props) => {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  await act(async () => root.render(React.createElement(Harness, props)))
  return { el, root }
}

const LEVELS = [
  ['local', 'ok', 'tick'],
  ['tools', 'warn', 'bang'],
  ['remote', 'error', 'question'],
  ['unknown', 'muted', 'question'],
]

for (const [level, tone, glyph] of LEVELS) {
  test(`privacy button: ${level} has the ${tone} tone, the ${glyph} glyph and the level in its name`, async () => {
    const { el, root } = await mount({ level })
    const b = el.querySelector('[data-testid="chat-privacy"]')
    assert.equal(b.dataset.level, level)
    assert.equal(b.dataset.tone, tone)
    assert.equal(b.getAttribute('aria-label'), `privacy.name{"label":"privacy.level.${level}.label"}`)
    assert.ok(b.getAttribute('title').includes(`privacy.level.${level}.summary`), 'the tooltip carries the sentence of the level')
    assert.ok(b.getAttribute('title').startsWith(b.getAttribute('aria-label')), 'the tooltip starts with the name')
    assert.equal(b.querySelector('svg').dataset.glyph, glyph)
    assert.equal(b.textContent, '', 'icon only: no visible text')
    assert.ok(b.classList.contains('dk-btn--icon') && b.classList.contains('dk-btn--ghost') && b.classList.contains('dk-btn--sm'), 'same family as the Incognito and Live buttons')
    assert.equal(b.getAttribute('aria-haspopup'), 'dialog')
    assert.equal(b.getAttribute('aria-expanded'), 'false')
    await act(async () => root.unmount())
  })
}

test('privacy button: the glyphs of the three known levels differ', async () => {
  const seen = new Set()
  for (const [level] of LEVELS.slice(0, 3)) {
    const { el, root } = await mount({ level })
    seen.add(el.querySelector('svg').dataset.glyph)
    await act(async () => root.unmount())
  }
  assert.equal(seen.size, 3)
})

test('privacy button: nothing is drawn while the level is not known to the client', async () => {
  const { el, root } = await mount({ level: null })
  assert.equal(el.querySelector('[data-testid="chat-privacy"]'), null)
  await act(async () => root.unmount())
})

test('privacy button: a click opens the panel with the reasons and runs an action once', async () => {
  const actions = []
  const { el, root } = await mount({ level: 'tools', onAction: (a) => actions.push(a) })
  const b = el.querySelector('[data-testid="chat-privacy"]')
  await act(async () => b.dispatchEvent(new window.MouseEvent('click', { bubbles: true })))
  assert.equal(b.getAttribute('aria-expanded'), 'true')
  const panel = document.querySelector('[data-testid="chat-privacy-panel"]')
  assert.ok(panel, 'the panel is open')
  assert.equal(panel.dataset.level, 'tools')
  assert.equal(panel.querySelectorAll('[data-testid="chat-privacy-reason"]').length, 1)
  const act1 = panel.querySelector('button.cx-privacy-pop__act')
  assert.ok(act1, 'the reason has its action')
  await act(async () => act1.dispatchEvent(new window.MouseEvent('click', { bubbles: true })))
  await act(async () => { await new Promise((r) => setTimeout(r, 30)) })
  assert.equal(actions.length, 1)
  assert.equal(actions[0].kind, 'builtin')
  assert.equal(document.querySelector('[data-testid="chat-privacy-panel"]'), null, 'the panel closed')
  await act(async () => root.unmount())
})

test('privacy control: the footer keeps the pill with the label', async () => {
  const { el, root } = await mount({ level: 'remote', variant: 'pill' })
  const b = el.querySelector('[data-testid="chat-privacy"]')
  assert.ok(b.classList.contains('cx-privacy'))
  assert.equal(b.querySelector('.cx-privacy__label').textContent, 'privacy.level.remote.label')
  await act(async () => root.unmount())
})
