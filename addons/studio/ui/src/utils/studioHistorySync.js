// The Studio history kept by the add-on itself, per user.
//
// The add-on's executable keeps one history for each person in its own data
// directory and serves it to this page through page-only tools (ui-history-*),
// called with sdk.api.read as the signed-in person. When the add-on answers it
// is the record. The browser then keeps a cache per person, under the media
// key plus the opaque cacheKey the add-on hands out (the Studio is not told
// who is signed in), so two people sharing a browser never see each other's
// work. When the add-on cannot be reached the Studio keeps using the plain
// localStorage keys, as before, unless this browser already held someone's
// history: then it shows and keeps nothing until the add-on answers again.
//
// Merge rules: a tombstone always wins; an entry on both sides takes the
// add-on's copy; an entry only in the browser is uploaded if it was never
// synced (no serverVersion) and dropped if it was (deleted or trimmed
// elsewhere); an entry only in the add-on is added.
import { MEDIA_STORAGE_KEYS } from './mediaHistoryStore.js'

export const TOOLS = {
  list: 'ui-history-list',
  put: 'ui-history-put',
  remove: 'ui-history-delete',
  clear: 'ui-history-clear',
}
// The account whose cache this browser showed last. Read before the add-on
// answers only to know that a scoped cache exists; it is not shown until the
// add-on confirms the same account.
export const ACCOUNT_KEY = 'localai_studio_history_account'
// Set once the entries kept under the plain keys (before the add-on held the
// history) were imported into an account, so they go to one account only.
export const LEGACY_CLAIM_KEY = 'localai_studio_history_legacy_claimed'
const PENDING_DELETES_PREFIX = 'localai_studio_history_pending_deletes'
export const SYNC_EVENT = 'localai-studio-history-synced'
const CACHE_LIMIT = 100
// The most entries one save carries (the add-on's limit).
const PUT_BATCH = 50

// What the Studio keeps on a cached entry for the sync only; never uploaded.
const SYNC_FIELDS = ['serverVersion']

let verifiedKey = null // cacheKey confirmed by the add-on on this page load
let serverMode = null // null: not asked yet, true: the add-on is the record, false: local only
// True when this browser has held the add-on's history before but the add-on
// cannot say whose it is now (not reachable, offline): nothing is shown or
// kept, rather than one account's cache or old history in another's session.
let locked = false
let syncPromise = null
let listening = false // the 'online' listener is added once
let transport = null // (tool, args) => the tool's answer: sdk.api.read in the Studio, a fake in tests

// setStudioHistoryTransport gives the sync its way to call the add-on's
// tools: a function of the tool name and its arguments that resolves to the
// tool's answer. A new one means a new start of the add-on (LocalAI withdraws
// it while the browser is offline and starts it again afterwards), so the next
// sync asks again instead of keeping an answer from the start before.
export function setStudioHistoryTransport(fn) {
  transport = typeof fn === 'function' ? fn : null
  syncPromise = null
}

function storage() {
  try { return globalThis.localStorage || null } catch { return null }
}

function readJSON(key, fallback) {
  const ls = storage()
  try {
    const raw = ls?.getItem(key)
    return raw ? JSON.parse(raw) : fallback
  } catch { return fallback }
}

function writeJSON(key, value) {
  try { storage()?.setItem(key, JSON.stringify(value)) } catch { /* quota or no storage */ }
}

// The localStorage key the media type's entries live under right now, or
// null while a scoped cache exists but the add-on has not confirmed whose it
// is (show nothing rather than someone else's work).
export function historyStorageKey(mediaType) {
  const base = MEDIA_STORAGE_KEYS[mediaType]
  if (!base) return null
  if (verifiedKey) return `${base}:${verifiedKey}`
  if (locked) return null
  if (serverMode === false) return base
  return readJSON(ACCOUNT_KEY, null) ? null : base
}

export function isServerMode() {
  return serverMode === true
}

const millis = (v) => Math.max(0, Math.trunc(Number(v) || 0))

// The entry as the add-on stores it: the Studio's own record minus the
// sync-only fields.
export function toServerEntry(mediaType, entry) {
  const body = { ...entry }
  for (const f of SYNC_FIELDS) delete body[f]
  const createdAt = millis(entry.createdAt) || Date.now()
  return { id: String(entry.id), type: mediaType, entry: body, createdAt, updatedAt: millis(entry.updatedAt) || createdAt }
}

export function fromServerEntry(e) {
  return { ...(e.entry || {}), id: e.id, createdAt: e.createdAt || e.entry?.createdAt, serverVersion: e.version }
}

// mergeHistory applies the merge rules for one media type. It returns the
// merged list (newest first) and the local entries still to upload.
export function mergeHistory(local, server, tombstones) {
  const dead = new Set((tombstones || []).map(t => t.id))
  const remote = new Map()
  for (const e of server || []) if (!dead.has(e.id)) remote.set(e.id, fromServerEntry(e))
  const merged = new Map(remote)
  const upload = []
  for (const e of local || []) {
    if (!e || !e.id || dead.has(e.id) || remote.has(e.id)) continue
    if (e.serverVersion) continue // synced before, gone from the add-on since
    merged.set(e.id, e)
    upload.push(e)
  }
  const list = [...merged.values()].sort((a, b) => (Number(b.createdAt) || 0) - (Number(a.createdAt) || 0))
  return { list, upload }
}

// call runs one tool of the add-on and returns its answer. A refusal
// ({ok: false}) or no answer is an error, like a failed request.
async function call(tool, args) {
  if (!transport) throw new Error('studio history: no transport')
  const out = await transport(tool, args || {})
  if (!out || out.ok === false) throw new Error(out?.error || 'studio history: refused')
  return out
}

// put saves entries in batches the add-on accepts. It returns the version of
// each saved id, the ids the add-on did not save because they were deleted,
// and the ids it refused as invalid.
async function put(entries) {
  const saved = new Map()
  const deleted = new Set()
  const refused = new Set()
  for (let i = 0; i < entries.length; i += PUT_BATCH) {
    const out = await call(TOOLS.put, { entries: entries.slice(i, i + PUT_BATCH) })
    for (const s of out.saved || []) saved.set(s.id, s.version || 1)
    for (const id of out.deleted || []) deleted.add(id)
    for (const r of out.refused || []) refused.add(r.id)
  }
  return { saved, deleted, refused }
}

// Ids the last sync counted as deleted, per media type (tombstones and
// deletes still queued here). A page must never show one of them again.
let lastDeleted = {}

export function deletedInLastSync(mediaType) {
  return new Set(lastDeleted[mediaType] || [])
}

// keepPending decides which entries a page keeps on screen when a sync lands:
// the synced cache, plus entries made on this page that the add-on has not
// confirmed yet (the sync read the cache before they were saved). Nothing is
// kept when the cache now belongs to another account (prevKey set and
// different), and nothing the sync saw deleted comes back.
export function keepPending({ prev, cached, pendingIds, deleted, prevKey, key }) {
  if (prevKey && prevKey !== key) return { list: cached, kept: [] }
  const known = new Set(cached.map(e => e.id))
  const kept = (prev || []).filter(e => pendingIds.has(e.id) && !known.has(e.id) && !deleted.has(e.id))
  return { list: kept.length ? [...kept, ...cached] : cached, kept }
}

function notify() {
  try { globalThis.dispatchEvent?.(new Event(SYNC_EVENT)) } catch { /* no window */ }
}

function pendingKey(key = verifiedKey) {
  return `${PENDING_DELETES_PREFIX}:${key}`
}

// Deletes the add-on has not confirmed yet survive a reload and are sent
// again on the next sync, under the account whose history the page showed:
// one {id, type} per deleted entry, and one {clear: true, type, before} per
// Clear. A queued Clear never means "everything": replayed later, it must not
// delete results made on another device in between, so it covers the entries
// made up to the moment of the Clear, also those this browser never held (it
// keeps the newest 100 of a workspace, the add-on up to 1000).
function queueDeletes(items, key = verifiedKey) {
  if (!key || items.length === 0) return
  writeJSON(pendingKey(key), [...readJSON(pendingKey(key), []), ...items])
}

// sameAccount waits for the sync in flight and tells whether the add-on still
// holds the history of the account the page showed when the person deleted
// (shownKey). When it does not (the add-on not reachable, or another account
// signed in meanwhile), the delete is queued for that account instead.
async function sameAccount(shownKey) {
  const ok = await syncStudioHistory()
  if (!shownKey) return ok // nothing confirmed before: as the sync says
  return ok && verifiedKey === shownKey
}

function isQueuedClear(item) {
  return item?.clear === true && Number.isSafeInteger(item.before) && item.before > 0 &&
    (item.type === '' || Boolean(MEDIA_STORAGE_KEYS[item.type]))
}

// clearedBy tells whether a queued Clear covers the add-on's entry e.
function clearedBy(clears, e) {
  return clears.some(c => (!c.type || c.type === e.type) && (Number(e.createdAt) || 0) <= c.before)
}

// flushDeletes sends the queued deletes and returns the ones the add-on took
// and the ones still pending. Both count as deleted in the merge that follows.
async function flushDeletes() {
  if (!verifiedKey) return { sent: [], pending: [] }
  const queue = readJSON(pendingKey(), [])
  const pending = []
  const sent = []
  for (const item of queue) {
    let tool
    let args
    if (isQueuedClear(item)) {
      tool = TOOLS.clear
      args = item.type ? { type: item.type, before: item.before } : { before: item.before }
    } else if (typeof item?.id === 'string' && item.id && MEDIA_STORAGE_KEYS[item.type]) {
      tool = TOOLS.remove
      args = { id: item.id, type: item.type }
    } else continue // not a queued delete: drop it
    try {
      await call(tool, args)
      sent.push(item)
    } catch { pending.push(item) }
  }
  writeJSON(pendingKey(), pending)
  return { sent, pending }
}

// The entries this browser kept under the plain keys before the add-on held
// the history, for the one-time import into the first account that signs in.
function legacyEntries() {
  const out = []
  for (const [mediaType, key] of Object.entries(MEDIA_STORAGE_KEYS)) {
    for (const e of readJSON(key, [])) if (e?.id) out.push({ mediaType, local: e })
  }
  return out
}

async function claimLegacy(cacheKey) {
  if (readJSON(LEGACY_CLAIM_KEY, null)) return false
  const legacy = legacyEntries()
  if (legacy.length === 0) {
    writeJSON(LEGACY_CLAIM_KEY, cacheKey)
    return false
  }
  try {
    const { refused } = await put(legacy.map(l => toServerEntry(l.mediaType, l.local)))
    writeJSON(LEGACY_CLAIM_KEY, cacheKey)
    // An entry the add-on refused stays in this account's cache of this
    // browser rather than being lost.
    for (const { mediaType, local } of legacy) {
      if (!refused.has(String(local.id))) continue
      const key = `${MEDIA_STORAGE_KEYS[mediaType]}:${cacheKey}`
      writeJSON(key, [...readJSON(key, []), local])
    }
    // The entries now belong to that account (the add-on and its cache).
    // Leaving them under the plain keys would show them to whoever uses this
    // browser next while the add-on cannot be reached.
    for (const key of Object.values(MEDIA_STORAGE_KEYS)) {
      try { storage()?.removeItem(key) } catch { /* no storage */ }
    }
    return true
  } catch {
    return false // tried again on the next load
  }
}

function localOnly(isLocked) {
  serverMode = false
  verifiedKey = null
  locked = isLocked
  notify()
  return false
}

// listAll reads every workspace: one list per media type, so each answer
// stays inside the add-on's payload bound. The lists go one after the other:
// LocalAI lets an add-on answer only a few calls at once and refuses the rest
// with a 503, and one refused list fails the whole sync.
async function listAll() {
  const answers = []
  for (const type of Object.keys(MEDIA_STORAGE_KEYS)) answers.push(await call(TOOLS.list, { type }))
  return {
    cacheKey: answers[0]?.cacheKey,
    entries: answers.flatMap(a => a.entries || []),
    deleted: answers.flatMap(a => a.deleted || []),
  }
}

async function runSync() {
  let list
  try {
    list = await listAll()
  } catch {
    // The add-on cannot say whose history this is. On a browser that held an
    // account's history before, show and keep nothing; otherwise the browser
    // stays the record.
    return localOnly(Boolean(readJSON(ACCOUNT_KEY, null)))
  }
  verifiedKey = String(list.cacheKey || 'account')
  serverMode = true
  locked = false
  writeJSON(ACCOUNT_KEY, verifiedKey)
  const { sent, pending } = await flushDeletes()
  const imported = await claimLegacy(verifiedKey)
  if (sent.length > 0 || imported) {
    // The first answer predates those writes: it would bring back what the
    // queued deletes just removed.
    try { list = await listAll() } catch { /* keep the first answer */ }
  }

  const byType = {}
  for (const e of list.entries || []) (byType[e.type] ||= []).push(e)
  const deadByType = {}
  for (const t of list.deleted || []) (deadByType[t.type] ||= []).push(t)
  // Deletes just sent (in case the list could not be read again) and those
  // still waiting for the add-on count as deleted here; so does every entry
  // such a Clear covers.
  const clears = []
  for (const p of [...sent, ...pending]) {
    if (isQueuedClear(p)) clears.push(p)
    else (deadByType[p.type] ||= []).push({ id: p.id })
  }
  if (clears.length > 0) {
    for (const e of list.entries || []) if (clearedBy(clears, e)) (deadByType[e.type] ||= []).push({ id: e.id })
  }
  lastDeleted = Object.fromEntries(Object.entries(deadByType).map(([type, l]) => [type, l.map(t => t.id)]))

  for (const mediaType of Object.keys(MEDIA_STORAGE_KEYS)) {
    const key = historyStorageKey(mediaType)
    const { list: merged, upload } = mergeHistory(readJSON(key, []), byType[mediaType], deadByType[mediaType])
    const { saved, deleted } = await uploadEntries(mediaType, upload)
    const final = merged
      .filter(e => !deleted.has(e.id))
      .map(e => (saved.has(e.id) ? { ...e, serverVersion: saved.get(e.id) } : e))
      .slice(0, CACHE_LIMIT)
    writeJSON(key, final)
  }
  notify()
  return true
}

async function uploadEntries(mediaType, entries) {
  const none = { saved: new Map(), deleted: new Set() }
  if (entries.length === 0) return none
  try {
    return await put(entries.map(e => toServerEntry(mediaType, e)))
  } catch {
    return none // stays unsynced, uploaded on the next sync
  }
}

// startSync runs one sync that every caller shares. A sync the add-on did not
// answer is forgotten when it ends, so the next caller asks again: otherwise
// one failed call kept every later result of the page out of the history.
// A sync asked for while one is running (the browser is online again) starts
// when that one ends: two at once would add up their calls and write the same
// cache.
function startSync() {
  const run = (syncPromise ? syncPromise.then(runSync) : runSync()).then(ok => {
    if (!ok && syncPromise === run) syncPromise = null
    return ok
  })
  syncPromise = run
  return run
}

// syncStudioHistory asks the add-on once per page load (later calls share the
// answer, until a sync fails) and resolves true when the add-on holds the
// history.
export function syncStudioHistory() {
  if (!syncPromise) {
    startSync()
    if (!listening && typeof globalThis.addEventListener === 'function') {
      listening = true
      globalThis.addEventListener('online', () => { startSync() })
    }
  }
  return syncPromise
}

// saveRemote uploads a new or changed entry and resolves its version, -1
// when the entry was deleted on another browser before this upload landed,
// or null when the add-on does not hold the history or the upload failed (the
// entry then stays unsynced and goes up with the next sync).
export async function saveRemote(mediaType, entry) {
  if (!(await syncStudioHistory())) return null
  try {
    const { saved, deleted } = await put([toServerEntry(mediaType, entry)])
    if (deleted.has(entry.id)) return -1
    return saved.get(entry.id) || null
  } catch {
    return null
  }
}

export async function deleteRemote(mediaType, id) {
  const shownKey = verifiedKey
  const item = { id, type: mediaType }
  if (!(await sameAccount(shownKey))) {
    queueDeletes([item], shownKey)
    return
  }
  try {
    await call(TOOLS.remove, item)
  } catch {
    queueDeletes([item])
  }
}

// clearRemote clears one workspace, or all of them without a type. When the
// add-on cannot be reached, the Clear is queued for the entries made up to
// now, also those this browser never held.
export async function clearRemote(mediaType) {
  const shownKey = verifiedKey
  const items = [{ clear: true, type: mediaType || '', before: Date.now() }]
  if (!(await sameAccount(shownKey))) {
    queueDeletes(items, shownKey)
    return
  }
  try {
    await call(TOOLS.clear, mediaType ? { type: mediaType } : {})
  } catch {
    queueDeletes(items)
  }
}

// For tests: forget what this page load learnt from the add-on.
export function resetStudioHistorySync() {
  verifiedKey = null
  serverMode = null
  locked = false
  syncPromise = null
  listening = false
  lastDeleted = {}
}
