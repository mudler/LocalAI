// Placement rules, user limits and key revocations: the page says, and sends,
// what really happens.
import test from 'node:test'
import assert from 'node:assert/strict'
import { $, act, button, click, closeAll, mount, React, settle, type } from './domharness.mjs'
import { jsxServer } from './ssrjsx.mjs'

const h = React.createElement
const state = globalThis.__saves = { calls: [], quotas: [], placement: null }

const server = await jsxServer({
  // One `t` for every render: the key list reloads when it changes.
  'react-i18next': "const t = k => k; export const useTranslation = () => ({ t, i18n: { language: 'en' } })",
  '../../utils/api': `const s = () => globalThis.__saves
    const log = (...c) => { s().calls.push(c) }
    export const adminUsersApi = {
      setPermissions: async () => {}, setModels: async () => {}, setAddons: async () => ({}),
      deleteQuota: async (user, id) => { log('delete', id) },
      setQuota: async (user, q) => { log('set', q.model) },
      getQuotas: async () => ({ quotas: [] }),
    }
    export const apiKeysApi = {
      list: async () => ({ keys: [{ id: 'k1', name: 'ci', keyPrefix: 'sk-1', createdAt: '2026-01-01T00:00:00Z' }] }),
      revoke: async (id, options) => { log('revoke', id, options) },
    }`,
  './ResourceAccess': 'export const AddonAccess = () => null; export const ModelAccess = () => null',
  '../connect/AgentConnect': 'export default () => null',
  '../ModelPicker': 'export default () => null',
  './usePlacement': 'export const usePlacement = () => globalThis.__saves.placement',
})
const load = path => server.ssrLoadModule(path).then(m => m.default)
const AccessSheet = await load('/src/components/users/AccessSheet.jsx')
const ApiKeysPanel = await load('/src/components/users/ApiKeysPanel.jsx')
const PlacementSheet = await load('/src/components/placement/PlacementSheet.jsx')
test.afterEach(closeAll)
test.after(() => server.close())

const quota = (id, model) => ({ id, model, max_requests: 10, max_total_tokens: null, window: '1h', current_requests: 0, current_total_tokens: 0 })

async function saveLimits(quotas, edit) {
  state.calls = []
  const close = await mount(h(AccessSheet, {
    user: { id: 'u1', name: 'bob', role: 'user', quotas }, featureMeta: {}, availableModels: ['a', 'b', 'c'],
    onClose: () => {}, onSave: () => {}, addToast: () => {},
  }))
  for (const [row, model] of edit) await type(document.querySelectorAll('select[aria-label="Model"]')[row], model)
  await click(button('users.sheet.save'))
  await close()
  return state.calls.map(c => c.join(' '))
}

test('limits: a rule moved to another model removes the limit of the old one', async () => {
  assert.deepEqual(await saveLimits([quota('q1', 'a')], [[0, 'b']]), ['delete q1', 'set b'])
})

test('limits: two rules that swap models delete nothing', async () => {
  assert.deepEqual(await saveLimits([quota('q1', 'a'), quota('q2', 'b')], [[0, 'b'], [1, 'a']]), ['set b', 'set a'])
})

test('limits: a rule moved onto the model of another leaves one rule for it', async () => {
  assert.deepEqual(await saveLimits([quota('q1', 'a'), quota('q2', 'b')], [[0, 'b']]), ['delete q1', 'set b'])
})

test('placement: a new rule for a model that has one says so and offers to edit it', async () => {
  const saved = { model_name: 'qwen', min_replicas: 3, max_replicas: 4 }
  const opened = []
  state.placement = {
    sheet: { editing: false, initial: { model_name: 'qwen', min_replicas: 2 } }, nodes: [], nodeStatus: 'ready', aliases: {},
    rules: { rules: [saved] }, saveRule: () => {}, closeSheet: () => {}, openRule: rule => opened.push(rule),
  }
  const close = await mount(h(PlacementSheet))
  assert.ok($('[data-testid="rule-exists"]'))
  assert.ok(button('sheet.replace'), 'the save button says it replaces')
  assert.equal(button('sheet.save'), undefined)
  await click(button('sheet.editExisting'))
  assert.deepEqual(opened, [saved])
  await close()
})

test('placement: a model with no rule gets no warning', async () => {
  state.placement = { ...state.placement, rules: { rules: [] } }
  const close = await mount(h(PlacementSheet))
  assert.equal($('[data-testid="rule-exists"]'), null)
  assert.ok(button('sheet.save'))
  await close()
})

test('api keys: a revocation still waiting is sent when the page goes away', async () => {
  state.calls = []
  const close = await mount(h(ApiKeysPanel, { addToast: () => {} }))
  await click(button('account.apiKeys.revoke'))
  assert.equal(state.calls.length, 0, 'the undo window is open')
  await act(async () => { window.dispatchEvent(new window.Event('pagehide')) })
  await settle()
  assert.deepEqual(state.calls, [['revoke', 'k1', { keepalive: true }]])
  await close()
})

test('api keys: undo before the page goes away sends nothing', async () => {
  state.calls = []
  const close = await mount(h(ApiKeysPanel, { addToast: () => {} }))
  await click(button('account.apiKeys.revoke'))
  await click(button('account.apiKeys.undo'))
  await act(async () => { window.dispatchEvent(new window.Event('pagehide')) })
  await close()
  assert.deepEqual(state.calls, [])
})
