// The Overview must not report good news it could not read: a failed request
// is an unknown status, and a failed cluster probe is not a single node.
import assert from 'node:assert/strict'
import test from 'node:test'
import React, { act } from 'react'
import { JSDOM } from 'jsdom'
import { MemoryRouter } from 'react-router-dom'

import { jsxServer } from './ssrjsx.mjs'

const dom = new JSDOM('<div></div>', { url: 'http://localhost/' })
for (const [name, value] of Object.entries({ window: dom.window, document: dom.window.document, IS_REACT_ACT_ENVIRONMENT: true })) {
  Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })
}
const { createRoot } = await import('react-dom/client')

const fail = (status, message) => () => Promise.reject(Object.assign(new Error(message), { status }))
const give = (value) => () => Promise.resolve(value)
const NODE = { id: 'n1', name: 'atlas', status: 'healthy', healthy: true, total_ram: 100, available_ram: 50 }
const healthy = () => ({
  nodes: give([NODE]),
  resources: give({ type: 'ram', ram: { total: 100, used: 10 } }),
  traces: give({ total: 3, errors: 0, p95_ms: 5, buckets: [] }),
  installed: give([{}]),
  models: give({ data: [{}] }),
  system: give({ loaded_models: [] }),
  loads: give([]),
  crashes: give({ runs: [] }),
  runs: give({ runs: [] }),
  log: give([]),
  replicas: give([]),
  users: give([{ id: 'a', role: 'admin', status: 'active' }]),
  operations: { operations: [], error: null, loading: false, refetch() {} },
  updates: { rows: [], backend: {}, models: {}, addons: {}, refresh() {} },
})
globalThis.fake = healthy()

const server = await jsxServer({
  '../utils/api': `
    const call = (name) => () => globalThis.fake[name]()
    export const nodesApi = { list: call('nodes'), allModels: call('replicas'), getBackendLogLines: call('log') }
    export const backendLogsApi = { getLines: call('log') }
    export const resourcesApi = { get: call('resources') }
    export const tracesApi = { summary: call('traces') }
    export const backendsApi = { listInstalled: call('installed') }
    export const modelsApi = { listCapabilities: call('models') }
    export const systemApi = { info: call('system') }
    export const loadOutcomesApi = { list: call('loads'), dismiss: (o) => globalThis.fake.dismiss(o) }
    export const backendRunsApi = { list: call('crashes'), dismiss: (r) => globalThis.fake.dismiss(r) }
    export const backendControlApi = { load: (b) => globalThis.fake.load(b) }
    export const adminUsersApi = { list: call('users') }
    export const updateRunsApi = { list: call('runs'), dismiss: (id) => globalThis.fake.dismissRun(id) }`,
  '../context/AuthContext': 'export const useAuth = () => ({ authEnabled: true, isAdmin: true })',
  '../hooks/useOperations': 'export const useOperations = () => globalThis.fake.operations',
  './UpdatesContext': 'export const useUpdates = () => globalThis.fake.updates',
  '../contexts/UpdatesContext': 'export const useUpdates = () => globalThis.fake.updates',
  '../hooks/useActivityFeed': `
    const none = () => {}
    export const useActivityFeed = () => ({ operations: [], history: globalThis.fake.records || [], historyError: globalThis.fake.recordsError || '', historyLoaded: true, fetchHistory: none })`,
  '../hooks/useUpgradeRun': 'export const useUpgradeRun = () => ({ run: null, running: false })',
  '../components/changes/useRunning': 'export const useRunning = () => ({ count: globalThis.fake.running || 0, list: {}, undo: null })',
  '../components/changes/RunningList': 'export default () => "running-list"',
  '../components/changes/CancelUndo': 'export default () => null',
  '../hooks/useOperationActions': 'export const useOperationActions = () => ({ dismiss: (id) => globalThis.fake.dismissJob(id) }); export const isRetryable = () => false',
  '../components/admin/AdminPage': `
    import React from 'react'
    export default ({ supporting, children }) => React.createElement('div', null, supporting, children)`,
  '../components/Icon': 'export default () => null',
  '../components/ui': `
    import React from 'react'
    export const Button = ({ children, onClick }) => React.createElement('button', { onClick }, children)
    export const StatusChip = ({ children }) => React.createElement('span', null, children)
    export const LoadError = ({ title, testId, onRetry, children }) => React.createElement('div', { 'data-testid': testId },
      title, children, React.createElement('button', { onClick: onRetry }, 'retry'))`,
})
test.after(() => server.close())
const { OperateSummaryProvider, useOperateSummary } = await server.ssrLoadModule('/src/contexts/OperateSummaryContext.jsx')
const { default: AdminOverview } = await server.ssrLoadModule('/src/pages/AdminOverview.jsx')

const run = (fn) => act(async () => { await fn(); await new Promise((r) => setTimeout(r, 5)) })

async function mount(changes = {}) {
  globalThis.fake = { ...healthy(), ...changes }
  const el = document.createElement('div')
  const root = createRoot(el)
  let summary
  const Probe = () => { summary = useOperateSummary(); return null }
  await run(() => root.render(React.createElement(MemoryRouter, null,
    React.createElement(OperateSummaryProvider, null,
      React.createElement(Probe), React.createElement(AdminOverview)))))
  const find = (id) => el.querySelector(`[data-testid="${id}"]`)
  return {
    find,
    text: () => el.textContent,
    headline: () => find('operate-headline'),
    refresh: () => run(() => summary.refresh()),
    retry: (id) => run(() => find(id).querySelector('button').click()),
    unmount: () => run(() => root.unmount()),
  }
}

const everything = {
  nodes: fail(500, 'database is unavailable'),
  resources: fail(500, 'x'), traces: fail(500, 'x'), installed: fail(500, 'x'),
  models: fail(500, 'x'), system: fail(500, 'x'), users: fail(500, 'x'), loads: fail(500, 'x'), replicas: fail(500, 'x'), runs: fail(500, 'x'),
}

test('overview: with every request failing the status is unknown, and Try again recovers', async () => {
  const page = await mount(everything)
  assert.equal(page.headline().dataset.kind, 'unknown')
  assert.doesNotMatch(page.text(), /scopeSingle|headline\.ok/)
  assert.equal(page.find('operate-attention-clear'), null)
  for (const id of ['overview-needs-error', 'overview-cluster-error', 'overview-traffic-error', 'overview-models-error', 'overview-recent-error']) {
    assert.ok(page.find(id), id)
  }
  Object.assign(globalThis.fake, healthy())
  await page.retry('overview-needs-error')
  assert.equal(page.headline().dataset.kind, 'ok')
  assert.match(page.headline().textContent, /scopeCluster/)
  assert.equal(page.find('overview-cluster-error'), null)
  assert.match(page.text(), /atlas/, 'the workers are read in the same try, not one poll later')
  await page.unmount()
})

test('overview: a server without distributed mode is a single node', async () => {
  for (const [status, message] of [[503, 'distributed mode not enabled'], [404, 'Not Found']]) {
    const page = await mount({ nodes: fail(status, message) })
    assert.equal(page.headline().dataset.kind, 'ok', message)
    assert.match(page.headline().textContent, /scopeSingle/)
    await page.unmount()
  }
})

test('overview: a probe that fails some other way does not make a single node', async () => {
  for (const [status, message] of [[500, 'failed to list nodes'], [503, 'HTTP 503'], [undefined, 'Failed to fetch']]) {
    const page = await mount({ nodes: fail(status, message) })
    assert.equal(page.headline().dataset.kind, 'unknown', message)
    assert.doesNotMatch(page.headline().textContent, /scopeSingle/)
    assert.ok(page.find('overview-cluster-error'))
    await page.unmount()
  }
})

test('overview: a cluster whose later reads fail is not shown as before', async () => {
  const page = await mount()
  assert.equal(page.headline().dataset.kind, 'ok')
  globalThis.fake.nodes = fail(503, 'HTTP 503')
  await page.refresh()
  assert.equal(page.headline().dataset.kind, 'unknown')
  assert.ok(page.find('overview-cluster-error'))
  assert.match(page.text(), /overview\.cluster/)
  await page.unmount()
})

test('overview: unread operations, updates or sign-ups leave the status unknown', async () => {
  const cases = {
    operations: { operations: [], error: 'boom', loading: false, refetch() {} },
    updates: { rows: [], backend: { error: new Error('boom') }, models: {}, addons: {}, refresh() {} },
    users: fail(500, 'boom'),
    loads: fail(500, 'boom'),
    runs: fail(500, 'boom'),
  }
  for (const [source, value] of Object.entries(cases)) {
    const page = await mount({ [source]: value })
    assert.equal(page.headline().dataset.kind, 'unknown', source)
    assert.ok(page.find('overview-needs-error'), source)
    assert.equal(page.find('operate-attention-clear'), null, source)
    await page.unmount()
  }
})

test('overview: a failed traffic read is said on its card only', async () => {
  const page = await mount({ traces: fail(500, 'boom') })
  assert.ok(page.find('overview-traffic-error'))
  assert.doesNotMatch(page.text(), /failures\.none/)
  assert.equal(page.headline().dataset.kind, 'ok')
  await page.unmount()
})

test('overview: what is known to need a person is still listed beside the unread part', async () => {
  const page = await mount({ nodes: give([{ ...NODE, status: 'unhealthy', healthy: false }]), users: fail(500, 'boom') })
  assert.ok(page.find('operate-attention-item'))
  assert.ok(page.find('overview-needs-error'))
  assert.equal(page.headline().dataset.kind, 'partial')
  await page.unmount()
})

test('overview: a failed load needs a person until it is dismissed', async () => {
  const outcome = { model: 'qwen3', node_id: 'n1', node_name: 'atlas', status: 'failed', error: 'could not load model: rpc error: code = Internal desc = it broke', started_at: '2026-10-08T14:31:50Z', ended_at: '2026-10-08T14:31:53.123456789Z' }
  const sent = []
  const page = await mount({
    log: give([{ timestamp: '2026-10-08T14:31:52Z', stream: 'stderr', text: '0.00.440.651 E llama_model_load: invalid magic' }]),
    loads: async () => (sent.length > 0 ? [] : [outcome]),
    replicas: give([{ model_name: 'qwen3', node_id: 'n2' }, { model_name: 'qwen3', node_id: 'n3' }]),
    dismiss: async (o) => { sent.push([o.model, o.node_id, o.ended_at]) },
  })
  const item = page.find('operate-attention-item')
  assert.match(item.textContent, /needs\.loadFailing/)
  assert.match(item.textContent, /logs\.cause\.badFile/, 'the reason of the log page')
  assert.doesNotMatch(item.textContent, /rpc error/)
  assert.doesNotMatch(item.textContent, /logs\.failure\.retry/, 'another worker would answer the load')
  await run(() => [...item.querySelectorAll('button')].find(b => /activity\.dismiss/.test(b.textContent)).click())
  assert.deepEqual(sent, [['qwen3', 'n1', '2026-10-08T14:31:53.123456789Z']], 'the time goes back as it came')
  assert.equal(page.find('operate-attention-item'), null)
  await page.unmount()
})

test('overview: a crash needs a person until it is dismissed', async () => {
  const sent = []
  const crash = { id: 'c1', process: 'qwen3#0', model: 'qwen3', node_id: 'n1', node_name: 'atlas', status: 'crashed', signaled: true, signal: 'SIGKILL', started_at: '2026-10-08T14:31:50Z', ended_at: '2026-10-08T14:35:00Z' }
  const page = await mount({
    crashes: async () => ({ runs: [{ ...crash, dismissed: sent.length > 0 }] }),
    dismiss: async (r) => { sent.push([r.node_id, r.id]) },
  })
  const item = page.find('operate-attention-item')
  assert.equal(item.dataset.kind, 'backend-crashed')
  assert.match(item.textContent, /needs\.crashedOn/)
  assert.match(item.textContent, /logs\.crash\.crashedSignalName/)
  assert.match(item.textContent, /logs\.crash\.load/)
  assert.match(item.textContent, /overview\.openLog/)
  await run(() => [...item.querySelectorAll('button')].find(b => /activity\.dismiss/.test(b.textContent)).click())
  assert.deepEqual(sent, [['n1', 'c1']])
  assert.equal(page.find('operate-attention-item'), null)
  await page.unmount()
})

test('overview: unread processes leave the status unknown', async () => {
  const page = await mount({ crashes: fail(500, 'no') })
  assert.equal(page.headline().dataset.kind, 'unknown')
  await page.unmount()
})

test('overview: a server that keeps no update runs has none to miss', async () => {
  const page = await mount({ runs: fail(503, 'update runs are not available') })
  assert.equal(page.headline().dataset.kind, 'ok')
  assert.equal(page.find('overview-recent-error'), null)
  assert.ok(page.find('overview-recent-none'))
  await page.unmount()
})

const RUN = {
  id: 'r1', state: 'finished', source: 'manual', actor: 'a', created_at: '2026-10-08T14:00:00Z', finished_at: '2026-10-08T14:02:00Z',
  items: [{ key: 'gallery:x', kind: 'gallery', name: 'llama-cpp', from: '1', to: '2', phase: 'failed', job_id: 'j1' }, { key: 'gallery:y', kind: 'gallery', name: 'whisper', from: '1', to: '2', phase: 'updated', job_id: 'j2' }],
}

test('overview: a run that ended with a failure is one item, and its job is not a second one', async () => {
  const sent = []
  const operations = { operations: [{ jobID: 'j1', name: 'llama-cpp', isBackend: true, error: 'no space' }], error: null, loading: false, refetch() {} }
  const page = await mount({
    operations, runs: async () => ({ runs: [{ ...RUN, dismissed: sent.length > 0 }] }),
    dismissRun: async (id) => { sent.push(id) }, dismissJob: async (id) => { sent.push(id); operations.operations = [] },
  })
  const item = page.find('operate-attention-item')
  assert.equal(item.dataset.kind, 'run-attention')
  assert.equal(page.find('operate-needs-count').textContent, '1')
  assert.match(item.textContent, /llama-cpp/)
  assert.doesNotMatch(item.textContent, /whisper/)
  await run(() => [...item.querySelectorAll('button')].find(b => /activity\.dismiss/.test(b.textContent)).click())
  assert.deepEqual(sent, ['r1', 'j1'], 'its failed job goes with it')
  assert.ok(page.find('overview-recent-item'), 'the history keeps it')
  await page.unmount()
})

test('overview: an update that waits for an answer needs a person, one that can start does not', async () => {
  const row = { id: 'addon:notes', kind: 'addon', name: 'Notes', to: '2' }
  const updates = (state, extra) => ({ rows: [{ ...row, state, ...extra }], backend: {}, models: {}, addons: {}, refresh() {} })
  let page = await mount({ updates: updates('held') })
  assert.equal(page.find('operate-attention-item').dataset.kind, 'update-held')
  assert.equal(page.find('overview-can-start'), null)
  await page.unmount()
  page = await mount({ updates: updates('ready', { covered: true }) })
  assert.equal(page.find('operate-attention-item'), null)
  assert.equal(page.headline().dataset.kind, 'ok')
  assert.match(page.find('overview-can-start').textContent, /overview\.automatic/)
  await page.unmount()
  page = await mount({ updates: updates('ready', { covered: true, heldBack: true }) })
  assert.doesNotMatch(page.find('overview-can-start').textContent, /overview\.automatic/, 'the server does not start a release that failed')
  await page.unmount()
})

test('overview: on a cluster the models card counts replicas and names their workers', async () => {
  const page = await mount({ replicas: give([
    { model_name: 'qwen3', node_id: 'n1', state: 'loaded' }, { model_name: 'qwen3', node_id: 'n2', state: 'idle' }, { model_name: 'x', node_id: 'n1', state: 'loading' },
  ]) })
  const card = page.find('overview-models')
  assert.match(card.textContent, /overview\.loaded2/)
  assert.equal(card.querySelectorAll('.ov-list li').length, 1)
  await page.unmount()
})

test('overview: a failure without a known reason quotes the server without the wrapper', async () => {
  const page = await mount({
    loads: give([{ model: 'x', status: 'failed', error: 'could not load model: rpc error: code = Internal desc = it broke', started_at: '2026-10-08T14:31:50Z', ended_at: '2026-10-08T14:31:53Z' }]),
    log: fail(502, 'no log'),
  })
  const text = page.find('operate-attention-item').textContent
  assert.match(text, /logs\.failure\.reported/)
  assert.doesNotMatch(text, /rpc error/)
  await page.unmount()
})
