// The Storage tab of one worker, as logic: what GET /api/nodes/{id}/reclaim
// says (core/services/nodes/worker_storage.go), the drafts a person has typed
// and what a save of them sends. Nothing here draws or talks to the server.
//
// Drafts are kept apart from the answer of the server, so a refresh never
// replaces what someone is typing.

import { storageFieldError } from './storageReclaim.js'

export const NODE_CATEGORIES = ['models', 'staging']

// The words of a category are keyed apart from those of the Settings page:
// "models" there are installed models, here they are staged copies.
export const textIdOf = (category) => (category === 'models' ? 'staged' : 'staging')

export const NODE_FIELDS = [
  { key: 'enabled' },
  { key: 'max_size', check: 'size' },
  { key: 'min_free', check: 'minFree' },
  { key: 'ttl', check: 'ttl' },
]

export const BLOCK_CODES = ['disabled', 'shared_directory', 'older_workers', 'unverified', 'frontend_unreachable', 'overlapping_directories']
export const PROTECTED_CODES = ['in_use', 'pinned', 'replica', 'recent', 'transferring', 'unknown', 'cannot_resend', 'blocked']

export const fieldCheck = (key) => NODE_FIELDS.find(f => f.key === key)

// The category in the shape of the Settings page's, so that the same figures,
// bar and dry run dialog read both.
export function categoryOf(state) {
  return {
    ...state,
    available: true,
    enabled: Boolean(state?.settings?.enabled?.value),
    limits: state?.limits || {},
  }
}

export const valueOf = (state, key) => state?.settings?.[key]?.value ?? (key === 'enabled' ? false : '')
export const sourceOf = (state, key) => state?.settings?.[key]?.source || 'default'

// The drafts of a category after one field changed. A value equal to the one
// in force is no draft.
export function withDraft(drafts, state, key, value) {
  const next = { ...drafts }
  if (value === valueOf(state, key)) delete next[key]
  else next[key] = value
  return next
}

// The drafts left after the server took `sent`: a field typed again while the
// save ran stays a draft.
export function afterSave(drafts, sent) {
  return Object.fromEntries(Object.entries(drafts).filter(([key, value]) => !(key in sent) || sent[key] !== value))
}

export function draftErrors(drafts) {
  const out = {}
  for (const [key, value] of Object.entries(drafts)) {
    const field = fieldCheck(key)
    const problem = field?.check ? storageFieldError(field, value) : ''
    if (problem) out[key] = problem
  }
  return out
}

// What an admin stored for a worker, as rows. Absent fields are not stored.
export function overrideRows(override) {
  return NODE_CATEGORIES.flatMap(category => NODE_FIELDS
    .filter(f => override?.[category]?.[f.key] !== undefined && override?.[category]?.[f.key] !== null)
    .map(f => ({ category, key: f.key, value: override[category][f.key] })))
}

export const hasOverride = (override, category) => overrideRows(override).some(r => r.category === category)

// Why a staged model stays: its own reason, else what keeps every model of the
// category. A worker gives no reason of its own while the category is off, and
// then no model may read as one that goes.
export function keptCode(state, model) {
  if (model.protected_reason) return model.protected_reason
  if (!state?.unavailable_reason) return ''
  return state.unavailable_reason === 'disabled' ? 'off' : 'blocked'
}

// The answer of a run, as the dry run dialog reads a plan. A worker that did
// not answer a real run may or may not have deleted, which is its own error.
export function planOfRun(view, dryRun) {
  const fail = (code) => {
    const err = new Error(view?.message || '')
    err.code = code
    return err
  }
  if (view && view.supported === false) throw fail('unsupported')
  if (!view?.reachable || !view.plan) throw fail(dryRun ? 'unreachable' : 'unknown_outcome')
  const blocked = view.reason && view.reason !== 'disabled'
  return {
    ...view.plan,
    evict: view.plan.evict || [],
    protected: view.plan.protected || [],
    deleted: view.plan.deleted || [],
    skipped: view.plan.skipped || [],
    block: blocked ? { code: view.reason, message: view.message || '' } : null,
  }
}
