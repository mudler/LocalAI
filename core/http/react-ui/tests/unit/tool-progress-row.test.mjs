import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import ts from 'typescript'
import i18next from 'i18next'
import * as live from '../../src/utils/chatLive.js'
import * as labels from '../../src/utils/toolLabels.js'

// Render the live flow, including its real grouping, Step and i18n text.
// Only the icon and unrelated imported cards do not need a browser here.
const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
const i18n = i18next.createInstance()
await i18n.init({ lng: 'en', resources: { en: { chats: JSON.parse(read('../../public/locales/en/chats.json')) } } })
const deps = {
  'react/jsx-runtime': await import('react/jsx-runtime'), react: React,
  'react-i18next': { useTranslation: ns => ({ t: i18n.getFixedT('en', ns), i18n }) },
  '../../utils/chatLive': live, '../../utils/toolLabels': labels, '../Icon': { default: () => null },
}
function load(path, extra = {}) {
  const compiled = ts.transpileModule(read(path), {
    compilerOptions: { jsx: ts.JsxEmit.ReactJSX, target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS }, fileName: path.split('/').pop(),
  }).outputText
  const exports = {}
  new Function('require', 'exports', compiled)(name => extra[name] || deps[name] || {}, exports)
  return exports
}
const PrepProgress = load('../../src/components/chat/PrepProgress.jsx', { '../../utils/modelLedger': { cssVars: vars => vars } })
const exports = load('../../src/components/chat/ActivityFold.jsx', { './PrepProgress': PrepProgress, '../../addons/useAddonRegistry': { useAddonTitle: () => '' } })
const render = state => renderToStaticMarkup(React.createElement(exports.StreamingFlow, { live: state }))

test('a grouped search invocation shows progress only inside its row, then resumes normal execution', () => {
  let state = live.emptyLive()
  for (const id of ['one', 'two', 'three']) state = live.toolStart(state, { name: 'search', summary: id, call_id: id })
  const update = wait => { state = live.toolProgress(state, { call_id: 'two', progress: wait }) }
  update({ message: 'Indexing documents', percent: 40 })
  const rows = render(state).split('data-testid="chat-step"').slice(1)
  assert.equal(rows.length, 3)
  assert.doesNotMatch(rows[0] + rows[2], /role="progressbar"/)
  assert.match(rows[1], /role="progressbar" aria-label="Indexing documents"[^>]*aria-valuenow="40"/)
  update({ message: 'Indexing documents' })
  assert.match(render(state), /aria-label="Indexing documents"[^>]*data-indeterminate=""/)
  assert.doesNotMatch(render(state), /aria-valuenow/)
  update(null)
  assert.doesNotMatch(render(state), /role="progressbar"/)
  state = live.toolEnd(state, { name: 'search', call_id: 'two', ok: false })
  update({ message: 'Indexing documents', percent: 99 })
  assert.doesNotMatch(render(state), /role="progressbar"/)
})

test('the step line of a confirmed add-on call reads as words, not as the raw tool id and the host word', () => {
  let state = live.emptyLive()
  state = live.toolStart(state, { name: 'addon__business__document-issue', summary: 'confirmed', call_id: 'a' })
  const html = render(state)
  assert.doesNotMatch(html, /addon__business__document-issue/)
  assert.match(html, /document issue/)
  // The host's word goes through the translator (the test translator answers with the key).
  assert.match(html, /steps\.confirmed/)
  assert.doesNotMatch(html, />confirmed</)
})
