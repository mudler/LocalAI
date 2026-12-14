// Fixtures of the Storage group of Settings: GET /api/storage and
// POST /api/storage/reclaim in the shape of core/services/reclaim/view.go, and
// one function that answers them and records what the page sends.
//
// Pure of Playwright imports so a script that is not a test can use it too.

const GB = 1024 ** 3
const days = (n) => new Date(Date.now() - n * 86400000).toISOString()

export function category(name, overrides = {}) {
  return {
    category: name, available: name !== 'staging', enabled: false, used_bytes: 0, item_count: 0, protected_count: 0,
    limits: { max_size_bytes: 0, min_free_bytes: 0, min_free_percent: 0, ttl_seconds: 0 },
    disk_free_bytes: 88 * GB, disk_total_bytes: 931 * GB, ...overrides,
  }
}

const limits = (o) => ({ max_size_bytes: 0, min_free_bytes: 0, min_free_percent: 0, ttl_seconds: 0, ...o })

export function statusFixture({ enabled = true, over = false, events = enabled } = {}) {
  return {
    categories: [
      category('models', {
        enabled, used_bytes: (over ? 312 : 120) * GB, item_count: 16, protected_count: 2,
        limits: limits({ max_size_bytes: 279 * GB, min_free_percent: 5 }),
      }),
      category('outputs', {
        enabled, used_bytes: 18.4 * GB, item_count: 1284, protected_count: 3,
        limits: limits({ ttl_seconds: 7 * 86400 }),
      }),
      category('staging'),
    ],
    recent_events: events ? [
      { time: days(0.1), category: 'outputs', id: 'audio/7c1e9a.wav', size_bytes: 2.1 * 1024 ** 2, last_used: days(8), reason: 'ttl' },
      { time: days(1), category: 'models', id: 'phi-4-mini-instruct', size_bytes: 2.5 * GB, last_used: days(48), reason: 'size_cap' },
    ] : [],
  }
}

const item = (id, size, age, reason) => ({ id, size_bytes: size * GB, last_used: days(age), ...(reason ? { reason } : {}) })

export function planFixture(overrides = {}) {
  const evict = [
    item('mistral-small-3.2-24b-instruct', 14.3, 62, 'size_cap'),
    item('gemma-3-12b-it', 8.1, 41, 'size_cap'),
    item('flux.1-schnell', 22.4, 33, 'size_cap'),
  ]
  const kept = [item('qwen3-32b-instruct', 19.8, 70), item('llama-3.3-70b-instruct', 40.2, 0.003)]
  return {
    category: 'models', enabled: true, dry_run: true, sufficient: true, bytes_freed: 44.8 * GB, shortfall_bytes: 0,
    evict, evict_total: evict.length, protected: kept, protected_total: kept.length,
    deleted: [], deleted_total: 0, skipped: [], ...overrides,
  }
}

export function resultFixture() {
  const plan = planFixture()
  return {
    ...plan, dry_run: false, bytes_freed: 22.4 * GB, deleted: plan.evict.slice(0, 2), deleted_total: 2,
    skipped: [plan.evict[2]],
  }
}

export const STORAGE_SETTINGS = {
  reclaim_interval: '10m0s',
  reclaim_models_enabled: true, reclaim_models_max_size: '300GB', reclaim_models_min_free: '10%', reclaim_models_ttl: '',
  reclaim_outputs_enabled: true, reclaim_outputs_max_size: '', reclaim_outputs_min_free: '', reclaim_outputs_ttl: '7d',
}

// `state.status`, `state.plan` and `state.reply` may be changed by a test;
// `state.requests` collects the bodies of the reclaim calls, in order.
export async function mockStorage(page, { status = statusFixture({ over: true }), plan = planFixture(), reply = null, distributed = false } = {}) {
  const state = { status, plan, reply, requests: [] }
  await page.route('**/api/storage', route => route.fulfill({ json: state.status }))
  await page.route('**/api/storage/reclaim', route => {
    const body = route.request().postDataJSON()
    state.requests.push(body)
    if (body.dry_run === false) return route.fulfill(state.reply || { json: resultFixture() })
    return route.fulfill({ json: state.plan })
  })
  await page.route('**/api/features', async route => {
    const response = await route.fetch()
    const features = await response.json()
    await route.fulfill({ json: { ...features, distributed } })
  })
  return state
}
