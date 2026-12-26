// The host RAM floor of the Large prompt cache: in a cluster the editor reads
// nothing of the server that answers, and on one machine the floor is a
// warning on a choice that stays selectable.
import test from 'node:test'
import assert from 'node:assert/strict'
import { $, closeAll, mount, React, settle } from './domharness.mjs'
import { jsxServer } from './ssrjsx.mjs'
import { normalizeSchema, PROMPT_CACHE_SET } from '../../src/utils/engineSettings.js'
import SCHEMA from '../../e2e/fixtures/engine-llamacpp-schema.json' with { type: 'json' }

const h = React.createElement
const GIB = 1024 * 1024 * 1024
const schema = normalizeSchema(SCHEMA)
const state = globalThis.__gate = { resources: null }

const server = await jsxServer({
  '../utils/api': 'export const resourcesApi = { get: async () => globalThis.__gate.resources }',
})
const { useHostMemory } = await server.ssrLoadModule('/src/hooks/useHostMemory.js')
const { useProfileSet } = await server.ssrLoadModule('/src/components/models/engine/useProfileSet.js')
const ProfileChoice = (await server.ssrLoadModule('/src/components/models/engine/ProfileChoice.jsx')).default
test.afterEach(closeAll)
test.after(() => server.close())

const t = (k, o) => (o ? `${k}:${Object.values(o).join('|')}` : k)
const frontend = { memory: { kind: 'unified', device: 'GPU', total: 32 * GIB }, ram: { total: 32 * GIB } }

async function hostOf(resources) {
  state.resources = resources
  let out
  const Probe = () => { out = useHostMemory(); return null }
  await mount(h(Probe))
  await settle()
  return out
}

test('useHostMemory: a cluster gives no kind and no sizes of the frontend', async () => {
  const single = await hostOf(frontend)
  assert.equal(single.ram, 32 * GIB)
  assert.equal(single.kind, 'unified')
  const cluster = await hostOf({ ...frontend, cluster: { enabled: true, node_count: 3, total_memory: 96 * GIB, is_gpu: true } })
  assert.equal(cluster.cluster, true)
  assert.equal(cluster.ram, 0, 'the frontend RAM is not the workers')
  assert.equal(cluster.total, 0)
  assert.equal(cluster.kind, '')
})

async function renderCache(hostMemory, memory = hostMemory) {
  const picks = []
  const Probe = () => {
    const s = useProfileSet({
      t, set: PROMPT_CACHE_SET, schema, values: {}, kind: 'unified', profiles: schema.promptCache,
      estimates: { answers: {}, status: 'idle' }, hasEstimate: false, memory, fraction: 1,
      onPick: (p) => picks.push(p), readOnly: false, customInChoice: true,
      memoryFor: () => null, hostMemory,
    })
    return h(ProfileChoice, { t, testId: 'rt-cache', title: 'Prompt cache', state: s })
  }
  await mount(h(Probe))
  return picks
}

test('Large below 64 GiB of system memory: selectable, with a warning', async () => {
  const picks = await renderCache(32 * GIB)
  const large = $('[data-testid="rt-cache-promptCacheLarge"]')
  assert.ok(large, 'the Large option is drawn')
  assert.equal(large.disabled, false, 'not locked')
  const warn = $('[data-testid="rt-cache-warn-promptCacheLarge"]')
  assert.ok(warn, 'a warning line')
  assert.equal(warn.textContent, 'engineSettings.quick.hostWarn:64 GB|32 GB')
  large.click()
  await settle()
  assert.equal(picks.length, 1, 'a click picks it')
  assert.equal(picks[0].id, 'promptCacheLarge')
})

test('Large with enough memory, or in a cluster: no warning', async () => {
  await renderCache(128 * GIB)
  assert.equal($('[data-testid="rt-cache-warn-promptCacheLarge"]'), null)
  await closeAll()
  await renderCache(0)
  assert.equal($('[data-testid="rt-cache-warn-promptCacheLarge"]'), null)
  assert.equal($('[data-testid="rt-cache-promptCacheLarge"]').disabled, false)
})
