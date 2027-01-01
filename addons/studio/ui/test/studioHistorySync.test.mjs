import assert from 'node:assert/strict'
import test from 'node:test'

import {
  ACCOUNT_KEY, LEGACY_CLAIM_KEY, TOOLS, clearRemote, deleteRemote, deletedInLastSync, fromServerEntry, historyStorageKey,
  isServerMode, keepPending, mergeHistory, resetStudioHistorySync, saveRemote, setStudioHistoryTransport,
  syncStudioHistory, toServerEntry,
} from '../src/utils/studioHistorySync.js'
import { MEDIA_STORAGE_KEYS } from '../src/utils/mediaHistoryStore.js'

// A localStorage stand-in, fresh for every test.
function memoryStorage() {
  const data = new Map()
  return {
    getItem: k => (data.has(k) ? data.get(k) : null),
    setItem: (k, v) => data.set(k, String(v)),
    removeItem: k => data.delete(k),
    get size() { return data.size },
  }
}

const entry = (id, createdAt, extra = {}) => ({
  id, createdAt, prompt: `prompt ${id}`, model: 'm', params: {}, results: [{ url: `/generated-videos/${id}.mp4` }], ...extra,
})
const serverEntry = (id, type, createdAt, version = 1) => ({ id, type, createdAt, version, entry: entry(id, createdAt) })

// A fake Studio add-on: one account, its entries and tombstones, the tools of
// the page, and a log of the calls it received.
function fakeAddon({ entries = [], deleted = [], cacheKey = 'acct1', down = false } = {}) {
  const calls = []
  const addon = { calls, entries, deleted, cacheKey, down, failDeletes: false, failListsAfter: Infinity }
  addon.transport = async (tool, args) => {
    calls.push({ tool, args: structuredClone(args) })
    if (addon.down) throw new Error('add-on not reachable')
    switch (tool) {
      case TOOLS.list: {
        if (calls.filter(c => c.tool === TOOLS.list).length > addon.failListsAfter) throw new Error('add-on not reachable')
        // A copy, like a real answer: later writes must not change an answer already sent.
        return structuredClone({
          ok: true, cacheKey: addon.cacheKey,
          entries: entries.filter(e => e.type === args.type),
          deleted: deleted.filter(t => t.type === args.type),
        })
      }
      case TOOLS.put: {
        const out = { ok: true, saved: [], deleted: [], refused: [] }
        for (const e of args.entries) {
          if (deleted.some(t => t.id === e.id)) { out.deleted.push(e.id); continue }
          entries.push({ ...e, version: 1 })
          out.saved.push({ id: e.id, version: 1 })
        }
        return out
      }
      case TOOLS.remove: {
        if (addon.failDeletes) throw new Error('add-on not reachable')
        for (const e of entries.filter(e => e.id === args.id)) entries.splice(entries.indexOf(e), 1)
        deleted.push({ id: args.id, type: args.type, version: 2 })
        return { ok: true, deleted: args.id }
      }
      case TOOLS.clear: {
        if (addon.failDeletes) throw new Error('add-on not reachable')
        const gone = entries.filter(e => (!args.type || e.type === args.type) && (!args.before || e.createdAt <= args.before))
        for (const e of gone) { entries.splice(entries.indexOf(e), 1); deleted.push({ id: e.id, type: e.type, version: 2 }) }
        return { ok: true, cleared: gone.length }
      }
    }
    return { ok: false, error: 'no such tool' }
  }
  return addon
}

function setup(addon) {
  globalThis.localStorage = memoryStorage()
  resetStudioHistorySync()
  setStudioHistoryTransport(addon.transport)
}

test('mergeHistory: tombstones win, the add-on copy wins, unsynced local entries are uploaded', () => {
  const local = [
    entry('both', 3, { prompt: 'local copy' }),
    entry('draft', 5),
    entry('gone-elsewhere', 2, { serverVersion: 4 }),
    entry('dead', 1),
  ]
  const server = [serverEntry('both', 'video', 3, 2), serverEntry('remote', 'video', 4)]
  const { list, upload } = mergeHistory(local, server, [{ id: 'dead' }])
  assert.deepEqual(list.map(e => e.id), ['draft', 'remote', 'both'])
  assert.equal(list.find(e => e.id === 'both').prompt, 'prompt both')
  assert.equal(list.find(e => e.id === 'both').serverVersion, 2)
  assert.deepEqual(upload.map(e => e.id), ['draft'])
})

test('toServerEntry keeps the Studio record and drops sync-only fields', () => {
  const e = toServerEntry('video', entry('v', 10, { serverVersion: 3, parentId: 'i', edge: 'animate' }))
  assert.equal(e.type, 'video')
  assert.equal(e.createdAt, 10)
  assert.equal(e.updatedAt, 10)
  assert.equal(e.entry.serverVersion, undefined)
  assert.equal(e.entry.parentId, 'i')
  assert.equal(fromServerEntry({ ...e, version: 3 }).serverVersion, 3)
})

test('without the add-on the plain keys stay in use', async () => {
  const addon = fakeAddon({ down: true })
  setup(addon)
  globalThis.localStorage.setItem(MEDIA_STORAGE_KEYS.video, JSON.stringify([entry('old', 1)]))
  assert.equal(await syncStudioHistory(), false)
  assert.equal(isServerMode(), false)
  assert.equal(historyStorageKey('video'), MEDIA_STORAGE_KEYS.video)
  assert.equal(await saveRemote('video', entry('x', 2)), null)
  await deleteRemote('video', 'old')
  // Only the lists of the first sync: no upload, delete or import.
  assert.ok(addon.calls.every(c => c.tool === TOOLS.list))
})

test('the sync lists each workspace on its own', async () => {
  const addon = fakeAddon()
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  assert.equal(await syncStudioHistory(), true)
  assert.deepEqual(addon.calls.map(c => c.args.type).sort(), Object.keys(MEDIA_STORAGE_KEYS).sort())
})

test('the sync never has two calls running: the host refuses calls beyond the limit of an add-on', async () => {
  const addon = fakeAddon({ entries: [serverEntry('s1', 'image', 50)] })
  let active = 0
  let most = 0
  setup({ transport: async (tool, args) => {
    active++
    most = Math.max(most, active)
    await new Promise(resolve => setTimeout(resolve, 1))
    try { return await addon.transport(tool, args) } finally { active-- }
  } })
  assert.equal(await syncStudioHistory(), true)
  assert.equal(most, 1)
})

test('after a failed sync the next result asks again and is saved', async () => {
  const addon = fakeAddon({ entries: [serverEntry('s1', 'video', 50)], down: true })
  setup(addon)
  // This browser held an account before, so a failed sync shows and keeps nothing.
  globalThis.localStorage.setItem(ACCOUNT_KEY, JSON.stringify('acct1'))
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  assert.equal(await syncStudioHistory(), false)
  assert.equal(historyStorageKey('video'), null)

  addon.down = false
  assert.equal(await saveRemote('video', entry('new', 60)), 1)
  assert.ok(addon.entries.some(e => e.id === 'new'))
  assert.equal(historyStorageKey('video'), `${MEDIA_STORAGE_KEYS.video}:acct1`)
})

test('a sync the add-on answered is not repeated', async () => {
  const addon = fakeAddon()
  setup(addon)
  await syncStudioHistory()
  const before = addon.calls.length
  assert.equal(await syncStudioHistory(), true)
  assert.equal(addon.calls.length, before)
})

test('with the add-on, the cache is per account and the legacy history is imported once', async () => {
  const addon = fakeAddon({ entries: [serverEntry('s1', 'image', 50)] })
  setup(addon)
  globalThis.localStorage.setItem(MEDIA_STORAGE_KEYS.video, JSON.stringify([entry('old', 1)]))

  assert.equal(await syncStudioHistory(), true)
  assert.equal(historyStorageKey('video'), `${MEDIA_STORAGE_KEYS.video}:acct1`)
  const imports = addon.calls.filter(c => c.tool === TOOLS.put)
  assert.equal(imports.length, 1)
  assert.deepEqual(imports[0].args.entries.map(e => [e.id, e.type]), [['old', 'video']])
  assert.equal(JSON.parse(globalThis.localStorage.getItem(LEGACY_CLAIM_KEY)), 'acct1')

  const videos = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  const images = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.image}:acct1`))
  assert.deepEqual(videos.map(e => e.id), ['old'])
  assert.deepEqual(images.map(e => e.id), ['s1'])
  assert.ok(videos[0].serverVersion > 0)

  // A second account on the same browser does not get the legacy history.
  const other = fakeAddon({ cacheKey: 'acct2' })
  resetStudioHistorySync()
  setStudioHistoryTransport(other.transport)
  assert.equal(historyStorageKey('video'), null) // nothing shown until the add-on says whose cache it is
  assert.equal(await syncStudioHistory(), true)
  assert.equal(other.calls.filter(c => c.tool === TOOLS.put).length, 0)
  assert.deepEqual(JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct2`)), [])
  assert.equal(JSON.parse(globalThis.localStorage.getItem(ACCOUNT_KEY)), 'acct2')
})

test('a large legacy history goes up in batches the add-on accepts', async () => {
  const addon = fakeAddon()
  setup(addon)
  const many = Array.from({ length: 120 }, (_, i) => entry(`old${i}`, i + 1))
  globalThis.localStorage.setItem(MEDIA_STORAGE_KEYS.image, JSON.stringify(many))
  assert.equal(await syncStudioHistory(), true)
  const puts = addon.calls.filter(c => c.tool === TOOLS.put)
  assert.deepEqual(puts.map(c => c.args.entries.length), [50, 50, 20])
  assert.equal(addon.entries.length, 120)
})

test('saveRemote uploads a new entry and returns its version', async () => {
  const addon = fakeAddon()
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  const version = await saveRemote('tts', entry('t1', 7))
  assert.equal(version, 1)
  const put = addon.calls.find(c => c.tool === TOOLS.put)
  assert.equal(put.args.entries.length, 1)
  assert.equal(put.args.entries[0].id, 't1')
  assert.equal(put.args.entries[0].type, 'tts')
  assert.equal(put.args.entries[0].entry.prompt, 'prompt t1')
})

test('saveRemote answers -1 for an entry deleted on another browser', async () => {
  const addon = fakeAddon({ deleted: [{ id: 't1', type: 'tts', version: 2 }] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  assert.equal(await saveRemote('tts', entry('t1', 7)), -1)
})

test('after the import, the old history is gone from the plain keys: a later visit without the add-on sees nothing', async () => {
  const alice = fakeAddon()
  setup(alice)
  globalThis.localStorage.setItem(MEDIA_STORAGE_KEYS.image, JSON.stringify([entry('alice-old', 1)]))
  assert.equal(await syncStudioHistory(), true)
  assert.equal(globalThis.localStorage.getItem(MEDIA_STORAGE_KEYS.image), null)

  // The add-on cannot be reached on the next load: the account is unknown.
  resetStudioHistorySync()
  setStudioHistoryTransport(fakeAddon({ down: true }).transport)
  assert.equal(await syncStudioHistory(), false)
  assert.equal(historyStorageKey('image'), null)

  // A refusal is the same.
  resetStudioHistorySync()
  setStudioHistoryTransport(async () => ({ ok: false, error: 'nope' }))
  assert.equal(await syncStudioHistory(), false)
  assert.equal(historyStorageKey('image'), null)
})

test('a delete queued offline is sent on the next load and the entry does not come back', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1), serverEntry('v2', 'video', 2)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await syncStudioHistory()
  addon.failDeletes = true
  await deleteRemote('video', 'v1')

  // Next page load, online again.
  addon.failDeletes = false
  resetStudioHistorySync()
  assert.equal(await syncStudioHistory(), true)
  assert.deepEqual(addon.entries.map(e => e.id), ['v2'])
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  assert.deepEqual(cached.map(e => e.id), ['v2'])
})

test('a delete still pending hides the entry even though the add-on still lists it', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await syncStudioHistory()
  addon.failDeletes = true
  await deleteRemote('video', 'v1')
  resetStudioHistorySync()
  await syncStudioHistory()
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  assert.deepEqual(cached, [])
})

test('a Clear that failed offline deletes what was made before it, not results made later elsewhere', async () => {
  const addon = fakeAddon({ entries: [serverEntry('old', 'image', 1)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await syncStudioHistory()
  addon.failDeletes = true
  await clearRemote('image')

  // Another device makes a new picture before this browser is back.
  addon.entries.push(serverEntry('newer', 'image', Date.now() + 60000))
  addon.failDeletes = false
  resetStudioHistorySync()
  await syncStudioHistory()
  assert.deepEqual(addon.entries.map(e => e.id), ['newer'])
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.image}:acct1`))
  assert.deepEqual(cached.map(e => e.id), ['newer'])
})

test('a Clear that failed offline also removes the older entries this browser never held', async () => {
  // The add-on keeps up to 1000 entries of a workspace; the browser only the newest 100.
  const entries = []
  for (let i = 1; i <= 150; i++) entries.push(serverEntry(`v${i}`, 'video', i))
  const addon = fakeAddon({ entries })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await syncStudioHistory()
  addon.failDeletes = true
  await clearRemote('video')

  // While the Clear waits, the add-on still lists all of them; none may show.
  addon.failDeletes = true
  resetStudioHistorySync()
  await syncStudioHistory()
  assert.deepEqual(JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`)), [])

  addon.entries.push(serverEntry('later', 'video', Date.now() + 60000))
  addon.failDeletes = false
  resetStudioHistorySync()
  await syncStudioHistory()
  assert.deepEqual(addon.entries.map(e => e.id), ['later'])
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  assert.deepEqual(cached.map(e => e.id), ['later'])
})

// A window stand-in, so that the sync's own 'online' listener can be fired.
async function withWindowEvents(fn) {
  const events = new EventTarget()
  globalThis.addEventListener = events.addEventListener.bind(events)
  globalThis.dispatchEvent = events.dispatchEvent.bind(events)
  try { await fn(events) } finally {
    delete globalThis.addEventListener
    delete globalThis.dispatchEvent
  }
}

test('going online while a sync runs starts the next one after it, and later callers wait for that one', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1)] })
  let active = 0
  let most = 0
  setup({ transport: async (tool, args) => {
    active++
    most = Math.max(most, active)
    await new Promise(resolve => setTimeout(resolve, 1))
    try { return await addon.transport(tool, args) } finally { active-- }
  } })
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await withWindowEvents(async (events) => {
    const first = syncStudioHistory()
    events.dispatchEvent(new Event('online'))
    const second = syncStudioHistory()
    assert.notEqual(second, first)
    assert.equal(await first, true)
    // Made after the first sync read the lists: only a second one sees it.
    addon.entries.push(serverEntry('v2', 'video', 2))
    assert.equal(await second, true)
  })
  assert.equal(most, 1)
  assert.equal(addon.calls.filter(c => c.tool === TOOLS.list).length, 2 * Object.keys(MEDIA_STORAGE_KEYS).length)
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  assert.ok(cached.some(e => e.id === 'v2'))
})

test('a delete or Clear made while the sync after reconnecting cannot reach the add-on is queued, not lost', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1), serverEntry('v2', 'video', 2), serverEntry('i1', 'image', 3)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await withWindowEvents(async (events) => {
    await syncStudioHistory()
    // The network is back, but the add-on does not answer the sync that follows.
    addon.down = true
    events.dispatchEvent(new Event('online'))
    // Both while that sync is still running.
    await Promise.all([deleteRemote('video', 'v1'), clearRemote('image')])
  })

  // Next page load, the add-on answers.
  addon.down = false
  resetStudioHistorySync()
  await syncStudioHistory()
  assert.deepEqual(addon.entries.map(e => e.id), ['v2'])
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  assert.deepEqual(cached.map(e => e.id), ['v2'])
})

test('a delete made just before another account signs in stays with the account it was made in', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await withWindowEvents(async (events) => {
    await syncStudioHistory()
    addon.cacheKey = 'acct2'
    events.dispatchEvent(new Event('online'))
    await Promise.all([deleteRemote('video', 'v1'), clearRemote('')])
  })
  assert.equal(addon.calls.some(c => c.tool === TOOLS.remove || c.tool === TOOLS.clear), false)

  // acct1 is back: its queued delete goes through then.
  addon.cacheKey = 'acct1'
  resetStudioHistorySync()
  await syncStudioHistory()
  assert.deepEqual(addon.calls.filter(c => c.tool === TOOLS.remove).map(c => c.args), [{ id: 'v1', type: 'video' }])
  assert.equal(addon.calls.filter(c => c.tool === TOOLS.clear).length, 1)
  assert.deepEqual(addon.entries, [])
})

test('when LocalAI starts the add-on again, the next sync asks it instead of keeping the failed answer', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1), serverEntry('v2', 'video', 2)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await withWindowEvents(async (events) => {
    await syncStudioHistory()
    // Offline: the delete is queued, then the add-on is withdrawn and the sync after reconnecting fails.
    addon.failDeletes = true
    await deleteRemote('video', 'v1')
    addon.down = true
    events.dispatchEvent(new Event('online'))
    assert.equal(await syncStudioHistory(), false)
    assert.equal(historyStorageKey('video'), null)

    // LocalAI starts the add-on again and hands the Studio a new transport.
    addon.down = false
    addon.failDeletes = false
    setStudioHistoryTransport(addon.transport)
    assert.equal(await syncStudioHistory(), true)
  })
  assert.deepEqual(addon.entries.map(e => e.id), ['v2'])
  assert.equal(historyStorageKey('video'), `${MEDIA_STORAGE_KEYS.video}:acct1`)
})

test('a Clear of every workspace sends no type', async () => {
  const addon = fakeAddon({ entries: [serverEntry('i', 'image', 1), serverEntry('v', 'video', 2)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await clearRemote('')
  const clear = addon.calls.find(c => c.tool === TOOLS.clear)
  assert.deepEqual(clear.args, {})
  assert.deepEqual(addon.entries, [])
})

test('a queued delete that went through stays deleted even when the list cannot be read again', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1), serverEntry('v2', 'video', 2)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await syncStudioHistory()
  addon.failDeletes = true
  await deleteRemote('video', 'v1')

  // Next load: the first lists work, the queued delete works, the lists after it fail.
  addon.failDeletes = false
  addon.failListsAfter = addon.calls.filter(c => c.tool === TOOLS.list).length + Object.keys(MEDIA_STORAGE_KEYS).length
  resetStudioHistorySync()
  assert.equal(await syncStudioHistory(), true)
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.video}:acct1`))
  assert.deepEqual(cached.map(e => e.id), ['v2'])
})

test('a queued item without an id or a workspace is dropped, not sent', async () => {
  const addon = fakeAddon()
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  globalThis.localStorage.setItem('localai_studio_history_pending_deletes:acct1', JSON.stringify([
    { all: true, type: 'image' }, { id: 'x' }, { clear: true, type: 'image' }, { clear: true, type: 'nope', before: 5 },
  ]))
  await syncStudioHistory()
  assert.equal(addon.calls.filter(c => c.tool === TOOLS.remove || c.tool === TOOLS.clear).length, 0)
  assert.deepEqual(JSON.parse(globalThis.localStorage.getItem('localai_studio_history_pending_deletes:acct1')), [])
})

test('an upload the add-on answers as deleted is dropped from the cache', async () => {
  const addon = fakeAddon({ deleted: [{ id: 'stale', type: 'sound', version: 3 }] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  // A cache that holds an entry this browser never uploaded, deleted elsewhere
  // so long ago that its tombstone is no longer listed.
  globalThis.localStorage.setItem(ACCOUNT_KEY, JSON.stringify('acct1'))
  globalThis.localStorage.setItem(`${MEDIA_STORAGE_KEYS.sound}:acct1`, JSON.stringify([entry('stale', 1), entry('fresh', 2)]))
  addon.deleted.length = 0
  addon.transport = (orig => async (tool, args) => {
    if (tool === TOOLS.put) {
      return { ok: true, saved: args.entries.filter(e => e.id !== 'stale').map(e => ({ id: e.id, version: 1 })), deleted: ['stale'], refused: [] }
    }
    return orig(tool, args)
  })(addon.transport)
  setStudioHistoryTransport(addon.transport)
  await syncStudioHistory()
  const cached = JSON.parse(globalThis.localStorage.getItem(`${MEDIA_STORAGE_KEYS.sound}:acct1`))
  assert.deepEqual(cached.map(e => [e.id, e.serverVersion]), [['fresh', 1]])
})

test('keepPending keeps only unconfirmed entries of this page, never a deleted one, never across accounts', () => {
  const cached = [entry('c1', 5)]
  const prev = [entry('new', 9), entry('done', 8), entry('gone', 7), entry('c1', 5)]
  const pendingIds = new Set(['new', 'gone'])
  const same = keepPending({ prev, cached, pendingIds, deleted: new Set(['gone']), prevKey: 'k:acct1', key: 'k:acct1' })
  assert.deepEqual(same.list.map(e => e.id), ['new', 'c1'])
  // made before the account was verified (no key yet): still this page's own work
  const verified = keepPending({ prev, cached, pendingIds, deleted: new Set(), prevKey: null, key: 'k:acct1' })
  assert.deepEqual(verified.kept.map(e => e.id), ['new', 'gone'])
  // the cache now belongs to another account: nothing carries over
  const other = keepPending({ prev, cached, pendingIds, deleted: new Set(), prevKey: 'k:acct1', key: 'k:acct2' })
  assert.deepEqual(other.list.map(e => e.id), ['c1'])
  assert.deepEqual(other.kept, [])
})

test('an entry made here and deleted on another device stays deleted after the next sync', async () => {
  const addon = fakeAddon({ entries: [serverEntry('v1', 'video', 1)] })
  setup(addon)
  globalThis.localStorage.setItem(LEGACY_CLAIM_KEY, JSON.stringify('acct1'))
  await syncStudioHistory()
  const key = historyStorageKey('video')
  // this tab made 'mine'; the upload went through, then another device deleted it
  const mine = entry('mine', 9)
  await saveRemote('video', mine)
  await deleteRemote('video', 'mine')
  // reconnect: the sync sees the tombstone and reports it to the page
  resetStudioHistorySync()
  await syncStudioHistory()
  assert.ok(deletedInLastSync('video').has('mine'))
  const cached = JSON.parse(globalThis.localStorage.getItem(key))
  // even if the page still counted 'mine' as pending, it does not come back
  const { list } = keepPending({ prev: [mine, ...cached], cached, pendingIds: new Set(['mine']),
    deleted: deletedInLastSync('video'), prevKey: key, key })
  assert.deepEqual(list.map(e => e.id), ['v1'])
})
