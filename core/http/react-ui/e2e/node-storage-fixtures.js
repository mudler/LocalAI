// Fixtures of the Storage tab of a worker: GET, PUT, DELETE and run of
// /api/nodes/{id}/reclaim in the shape of core/services/nodes/worker_storage.go
// and core/services/workerctl/reclaim.go, and one function that answers them
// and records what the page sends.
//
// Pure of Playwright imports so a script that is not a test can use it too.

export const GB = 1024 ** 3
export const NODE_ID = 'n1'
const DISK = 931 * GB
const ago = (days) => new Date(Date.now() - days * 86400000).toISOString()

const value = (v, source = 'default') => ({ value: v, source })
const limits = (o) => ({ max_size_bytes: 0, min_free_bytes: 0, min_free_percent: 0, ttl_seconds: 0, ...o })

const model = (id, size, age, why, frees = size) => ({
  id, size_bytes: size * GB, reclaimable_bytes: why ? 0 : frees * GB, last_used: ago(age), ...(why ? { protected_reason: why } : {}),
})

export const stagedModels = () => [
  model('driftwood-diffusion-xl', 31.5, 44),
  model('quartz-coder-32b-q4', 22.8, 29),
  model('heron-vision-12b-q5', 11.2, 17, '', 9.8),
  model('juniper-reranker-v2', 2.4, 15, 'pinned'),
  model('old-mill-13b-merge', 9.6, 12, 'unknown'),
  model('lantern-embed-small', 0.9, 6, 'replica'),
  model('meadow-7b-instruct-q6', 6.1, 0.002, 'in_use'),
  model('sparrow-tts-multi', 1.8, 0.004, 'recent'),
]

export function modelsCategory(overrides = {}) {
  return {
    category: 'models', available: true,
    settings: { enabled: value(true), max_size: value('110GB', 'override'), min_free: value('15%', 'flag'), ttl: value('') },
    limits: limits({ max_size_bytes: 110e9, min_free_percent: 15 }),
    used_bytes: 129.7 * GB, item_count: 8, protected_count: 5, disk_free_bytes: 97 * GB, disk_total_bytes: DISK,
    models: stagedModels(), models_total: 8, ...overrides,
  }
}

export function stagingCategory(overrides = {}) {
  return {
    category: 'staging', available: false, unavailable_reason: 'disabled', message: 'storage reclaim of this category is switched off on this worker',
    settings: { enabled: value(false), max_size: value(''), min_free: value(''), ttl: value('6h') },
    limits: limits({ ttl_seconds: 6 * 3600 }),
    used_bytes: 3.2 * GB, item_count: 4, protected_count: 1, disk_free_bytes: 97 * GB, disk_total_bytes: DISK, ...overrides,
  }
}

export function storageView(overrides = {}) {
  return {
    node_id: NODE_ID, node_name: 'alpha', supported: true, reachable: true,
    override: { revision: 2, models: { max_size: '110GB' } }, override_applied: true,
    categories: [modelsCategory(), stagingCategory()],
    recent_events: [
      { time: ago(1), category: 'models', id: 'cobalt-moe-8x7b', size_bytes: 26.3 * GB, last_used: ago(51), reason: 'free_space' },
      { time: ago(1.3), category: 'staging', id: 'localai-output-8830155.tmp', size_bytes: 0.6 * GB, last_used: ago(2), reason: 'ttl' },
    ],
    ...overrides,
  }
}

const item = (id, size, age, extra = {}) => ({ id, size_bytes: size * GB, last_used: ago(age), ...extra })

export function nodePlan(overrides = {}) {
  const evict = [
    item('driftwood-diffusion-xl', 31.5, 44, { reason: 'size_cap' }),
    item('quartz-coder-32b-q4', 22.8, 29, { reason: 'size_cap' }),
  ]
  const kept = [
    item('juniper-reranker-v2', 2.4, 15, { protected_reason: 'pinned' }),
    item('meadow-7b-instruct-q6', 6.1, 0.002, { protected_reason: 'in_use' }),
  ]
  return {
    category: 'models', enabled: true, dry_run: true, sufficient: true, bytes_freed: 54.3 * GB, shortfall_bytes: 0,
    evict, evict_total: evict.length, protected: kept, protected_total: kept.length,
    deleted: [], deleted_total: 0, skipped: [], ...overrides,
  }
}

export const run = (overrides = {}) => ({ node_id: NODE_ID, supported: true, reachable: true, plan: nodePlan(), ...overrides })

// `state.view`, `state.dry`, `state.real` and `state.settingsReply` may be
// changed by a test. `dry`, `real` and `settingsReply` are route.fulfill
// arguments or null for the usual answer. `state.sent` collects every change
// and run the page asked for, and `state.reads` counts the reads.
export async function mockNodeStorage(page, { view = storageView(), dry = null, real = null, node = {} } = {}) {
  const state = { view, dry, real, node, settingsReply: null, sent: [], reads: 0 }
  const json = (body) => ({ json: body })
  await page.route('**/api/features', r => r.fulfill(json({ distributed: true, agents: true, mcp: true })))
  await page.route(`**/api/nodes/${NODE_ID}`, r => r.fulfill(json({
    id: NODE_ID, name: 'alpha', node_type: 'backend', address: 'alpha.example:50051', status: 'healthy',
    total_disk: DISK, available_disk: 97 * GB, ...state.node,
  })))
  await page.route(`**/api/nodes/${NODE_ID}/models`, r => r.fulfill(json([])))
  await page.route(`**/api/nodes/${NODE_ID}/backends`, r => r.fulfill(json([])))
  await page.route(`**/api/nodes/${NODE_ID}/reclaim`, r => { state.reads += 1; return r.fulfill(state.view.status ? state.view : json(state.view)) })
  await page.route(new RegExp(`/api/nodes/${NODE_ID}/reclaim/settings`), r => {
    const request = r.request()
    state.sent.push(request.method() === 'DELETE'
      ? { method: 'DELETE', category: new URL(request.url()).searchParams.get('category') }
      : { method: 'PUT', body: request.postDataJSON() })
    return r.fulfill(state.settingsReply || json(state.view))
  })
  await page.route(`**/api/nodes/${NODE_ID}/reclaim/run`, r => {
    const body = r.request().postDataJSON()
    state.sent.push({ method: 'POST', body })
    if (body.dry_run === false) {
      const plan = nodePlan({ dry_run: false })
      return r.fulfill(state.real || json(run({ plan: { ...plan, deleted: plan.evict, deleted_total: plan.evict.length } })))
    }
    return r.fulfill(state.dry || json(run()))
  })
  return state
}
