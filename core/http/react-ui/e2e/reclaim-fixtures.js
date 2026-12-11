// What storage reclaim answers for the models of the ledger fixtures, in the
// shape of core/services/reclaim/view.go. The numbers are test data.
//
// Pure of Playwright imports so a script that is not a test can use it too.
import { GALLERY, GB } from './ledger-fixtures.js'
import { statusFixture } from './storage-fixtures.js'

const daysAgo = (n) => new Date(Date.now() - n * 86400000).toISOString()

// name: days since last use. The two oldest are due at the next check.
const AGES = {
  'llama-3.3-70b-instruct-iq2': 62, 'sdxl-turbo': 41, 'flux.1-schnell': 33, 'gemma-3-12b-it': 20,
  'whisper-medium': 15, 'mistral-small-3.2-24b': 9, 'my-finetune-q4': 6, 'qwen3-14b-instruct-q4': 4,
  'qwen3-14b-instruct': 2, 'bge-m3': 1, 'kokoro-82m': 0.5, 'qwen3-8b-instruct': 0.01, 'whisper-large-v3': 0.02,
}
const PROTECTED = ['qwen3-8b-instruct', 'whisper-large-v3']
// Every model of these fixtures takes 8 GB, so this is what stays when all the
// others are removed.
const KEPT = PROTECTED.length * 8 * GB
export const DUE = ['llama-3.3-70b-instruct-iq2', 'sdxl-turbo']

export function modelItems({ enabled = true, due = DUE } = {}) {
  let position = 0
  return Object.entries(AGES).sort((a, b) => b[1] - a[1]).map(([id, age]) => {
    const item = { id, size_bytes: 8 * GB, last_used: daysAgo(age), protected: PROTECTED.includes(id) }
    if (enabled && !item.protected) item.position = ++position
    if (enabled && due.includes(id)) item.due_reason = 'size_cap'
    return item
  })
}

const base = (overrides) => ({
  category: 'models', enabled: true, dry_run: true, sufficient: true, bytes_freed: 0, shortfall_bytes: 0,
  evict: [], evict_total: 0, protected: [], protected_total: 0, deleted: [], deleted_total: 0, skipped: [], ...overrides,
})

// Why a download of `incoming` does not fit, with the numbers agreeing with
// each other the way the server's do. `why` is 'kept' (the protected models
// leave too little room), 'too_large' or 'min_free'.
export function limitFixture(incoming, why = 'kept') {
  if (why === 'too_large') {
    return { limit_kind: 'max_size', limit: 12 * GB, kept_bytes: 0, larger_than_limit: true, shortfall_bytes: incoming - 12 * GB }
  }
  if (why === 'min_free') {
    // 30 GB free on the disk, and 32 GB can be removed.
    const keep = 80 * GB
    return { limit_kind: 'min_free', limit: keep, kept_bytes: KEPT, shortfall_bytes: keep - (30 * GB + 32 * GB - incoming) }
  }
  const limit = 20 * GB
  return { limit_kind: 'max_size', limit, kept_bytes: KEPT, shortfall_bytes: KEPT + incoming - limit }
}

// The plan for an install: 'deletes', 'cannot', 'too_large', 'min_free' or
// 'fits'.
export function installPlanFixture(kind, incoming, { enabled = true } = {}) {
  if (!enabled || kind === 'fits') return base({ enabled, incoming_bytes: incoming })
  if (kind !== 'deletes') {
    const { limit, ...why } = limitFixture(incoming, kind === 'cannot' ? 'kept' : kind)
    return base({ incoming_bytes: incoming, sufficient: false, limit_bytes: limit, ...why })
  }
  const evict = ['llama-3.3-70b-instruct-iq2', 'sdxl-turbo', 'flux.1-schnell', 'gemma-3-12b-it']
    .map(id => ({ id, size_bytes: 8 * GB, last_used: daysAgo(AGES[id]), reason: 'size_cap' }))
  return base({ incoming_bytes: incoming, evict, evict_total: evict.length, bytes_freed: 32 * GB })
}

// The gallery with sizes the server knows from the files of each entry, which
// is what makes a heads-up possible.
export const SIZED_GALLERY = GALLERY.map(e => ({ ...e, estimate: { ...e.estimate, sizeSource: 'files' } }))

// The storage_limit of a failed install job: the download of
// qwen3-32b-instruct (19.2 GB) fits a 20 GB cap alone, not beside what stays.
const NEEDED = Math.round(19.2 * GB)
export const failedLimit = (why) => ({ category: 'models', needed: NEEDED, ...limitFixture(NEEDED, why) })
export const LIMIT = failedLimit('kept')

// Answers GET /api/storage and POST /api/storage/reclaim. `unavailable` is a
// server that does not reclaim models, as a distributed frontend.
export async function mockReclaim(page, { enabled = true, plan = 'deletes', unavailable = false, due = DUE } = {}) {
  const requests = []
  await page.route('**/api/storage', route => {
    const status = statusFixture({ enabled })
    if (unavailable) status.categories[0] = { ...status.categories[0], available: false, enabled: false }
    return route.fulfill({ json: status })
  })
  await page.route('**/api/storage/reclaim', route => {
    const body = route.request().postDataJSON()
    requests.push(body)
    if (unavailable) return route.fulfill({ status: 404, json: { error: { message: 'no collector' } } })
    if (body.include_items) return route.fulfill({ json: base({ enabled, items: modelItems({ enabled, due }) }) })
    return route.fulfill({ json: installPlanFixture(plan, body.incoming_bytes, { enabled }) })
  })
  return requests
}

