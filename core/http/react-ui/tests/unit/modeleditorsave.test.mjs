// What the model editor keeps, sends and says around a save.
import test from 'node:test'
import assert from 'node:assert/strict'
import { $, act, button, click, closeAll, mount, React, settle, type } from './domharness.mjs'
import { jsxServer } from './ssrjsx.mjs'
import { createMemoryRouter, Outlet, RouterProvider } from 'react-router-dom'

const h = React.createElement
const field = (path, component, extra = {}) => ({ path, label: path, section: 'llm', component, order: 1, ...extra })
const state = globalThis.__editor = {
  yaml: '', patches: [], status: 'unloaded',
  metadata: {
    loading: false, error: null,
    sections: [{ id: 'llm', label: 'LLM', order: 0 }],
    fields: [
      field('context_size', 'number', { ui_type: 'int' }),
      field('parameters.temperature', 'number', { ui_type: 'float' }),
      field('engine_args', 'json-editor', { ui_type: 'map' }),
      field('router.candidates', 'code-editor', { ui_type: '[]object' }),
    ],
  },
}

const none = 'export default () => null'
const server = await jsxServer({
  '../utils/api': `export const modelsApi = {
    getEditConfig: async () => ({ config: globalThis.__editor.yaml }),
    patchConfig: async (name, patch) => { globalThis.__editor.patches.push(patch); return {} },
  }`,
  '../hooks/useConfigMetadata': 'export const useConfigMetadata = () => globalThis.__editor.metadata',
  '../hooks/useVramEstimate': 'export const useVramEstimate = () => ({})',
  '../hooks/useLoadedModel': `export const useLoadedModel = () => ({ status: globalThis.__editor.status })
    export const watchLoadedModel = () => {}
    export const refreshLoadedModels = () => {}`,
  '../hooks/useEngineSettings': 'export const useEngineForBackend = () => ({}); export const useEngineSchema = () => ({})',
  '../context/AuthContext': 'export const useAuth = () => ({ isAdmin: true })',
  '../components/FieldBrowser': none,
  '../components/TemplateSelector': none,
  '../components/FailoverChainStatus': 'export const ModelFailoverStatus = () => null',
  '../components/models/engine/EngineRuntimeSection': none,
  './CodeEditor': `import React from 'react'
    export default ({ value, onChange }) => React.createElement('textarea', { 'data-testid': 'code', value, onChange: e => onChange(e.target.value) })`,
})
const { default: ModelEditor } = await server.ssrLoadModule('/src/pages/ModelEditor.jsx')
test.afterEach(closeAll)
test.after(() => server.close())

async function open(yaml, status = 'unloaded') {
  Object.assign(state, { yaml, status, patches: [] })
  const router = createMemoryRouter([{
    path: '/', element: h(Outlet, { context: { addToast: () => {} } }),
    children: [
      { path: 'app/model-editor/:name', element: h(ModelEditor) },
      { path: 'app/other', element: h('p', null, 'other') },
    ],
  }], { initialEntries: ['/app/model-editor/m1'] })
  const close = await mount(h(RouterProvider, { router }))
  return { router, close }
}

const YAML = 'name: m1\ncontext_size: 8192\nparameters:\n  temperature: 0.5\nengine_args:\n  a: 1\n'
const save = () => $('[data-testid="editor-save"]')
const numbers = () => [...document.querySelectorAll('input[type="number"]')]
const json = () => $('textarea.cfr-textarea--mono')
const unloadBlocked = () => {
  const event = new window.Event('beforeunload', { cancelable: true })
  window.dispatchEvent(event)
  return event.defaultPrevented
}
const leave = async router => {
  await act(async () => { router.navigate('/app/other') })
  await settle()
}

test('model editor: leaving with unsaved changes asks first', async () => {
  const { router, close } = await open(YAML)
  assert.equal(unloadBlocked(), false)
  await type(numbers()[0], '4096')
  assert.equal(unloadBlocked(), true, 'closing the tab warns')
  await leave(router)
  assert.equal(router.state.location.pathname, '/app/model-editor/m1')
  assert.ok($('[role="alertdialog"]'), 'the app asks')
  await close()
})

test('model editor: an unchanged config leaves without a question', async () => {
  const { router, close } = await open(YAML)
  await leave(router)
  assert.equal(router.state.location.pathname, '/app/other')
  await close()
})

test('model editor: a removed field is sent as null and stays removed', async () => {
  const { close } = await open(YAML)
  await click(document.querySelectorAll('button[title="Remove field"]')[1])
  assert.equal(save().disabled, false, 'the removal can be saved')
  await click(save())
  assert.equal(state.patches[0].parameters.temperature, null)
  assert.equal(state.patches[0].context_size, 8192)
  assert.equal(save().disabled, true, 'nothing left to save')
  await close()
})

test('model editor: a key the file holds as null is not shown as a field', async () => {
  const { close } = await open('name: m1\ncontext_size: 8192\nparameters:\n  temperature: null\n')
  assert.equal(numbers().length, 1)
  assert.equal(save().disabled, true)
  await close()
})

test('model editor: text that does not parse as JSON blocks the save until fixed', async () => {
  const { router, close } = await open(YAML)
  await type(json(), '{"a": 2,')
  assert.equal(save().disabled, true)
  assert.ok($('[data-testid="editor-invalid"]'), 'the reason is next to the button')
  await click($('.me-section-head'))
  await click($('.me-section-head'))
  assert.equal(json().value, '{"a": 2,', 'folding the section keeps the text')
  await leave(router)
  assert.equal(router.state.location.pathname, '/app/model-editor/m1')
  await click(button('actions.cancel'))
  await type(json(), '{"a": 2}')
  assert.equal(save().disabled, false)
  await click(save())
  assert.deepEqual({ ...state.patches[0].engine_args }, { a: 2 })
  await close()
})

test('model editor: text that does not parse as YAML blocks the save', async () => {
  const { close } = await open('name: m1\ncontext_size: 8192\nrouter:\n  candidates:\n    - model: a\n')
  await type(numbers()[0], '4096')
  await type($('[data-testid="code"]'), '- model: [')
  assert.equal(save().disabled, true)
  await type($('[data-testid="code"]'), '- model: b\n')
  assert.equal(save().disabled, false)
  await close()
})

test('model editor: a running model says before saving that the save stops it', async () => {
  for (const [status, shown] of [['loaded', true], ['unloaded', false]]) {
    const { close } = await open(YAML, status)
    await type(numbers()[0], '4096')
    assert.equal(Boolean($('[data-testid="editor-stops-model"]')), shown, status)
    assert.equal(state.patches.length, 0)
    await close()
  }
})
