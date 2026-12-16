import test from 'node:test'
import assert from 'node:assert/strict'
import { deleteEntries, undoAll, visibleEntries, visibleTrash, withPaths } from '../../src/utils/workspaceOps.js'

const entries = [{ path: '/a' }, { path: '/b' }, { path: '/c' }]

test('workspaceOps: entries with a pending path are hidden', () => {
  assert.deepEqual(visibleEntries(entries, new Set(['/b'])).map(e => e.path), ['/a', '/c'])
  assert.equal(visibleEntries(entries, new Set()), entries)
})

test('workspaceOps: withPaths adds and removes without touching the old set', () => {
  const base = new Set(['/a'])
  const more = withPaths(base, ['/b', '/c'], true)
  assert.deepEqual([...more].sort(), ['/a', '/b', '/c'])
  assert.deepEqual([...base], ['/a'])
  assert.deepEqual([...withPaths(more, ['/a', '/c'], false)], ['/b'])
})

test('workspaceOps: Undo finds the deletes in folder history without browsing Trash', async () => {
  const removed = []
  const api = {
    remove: async p => { removed.push(p) },
    history: async path => {
      assert.equal(path, '/dir')
      return { entries: [
        { rev: 10, ops: [{ kind: 'create', path: '/dir/a' }] },
        { rev: 9, ops: [{ kind: 'delete', path: '/dir/b' }] },
        { rev: 7, ops: [{ kind: 'delete', path: '/other' }] },
        { rev: 5, ops: [{ kind: 'delete', path: '/dir/a' }] },
      ] }
    },
  }
  assert.deepEqual(await deleteEntries(api, [{ path: '/dir/a' }, { path: '/dir/b' }]), [9, 5])
  assert.deepEqual(removed, ['/dir/a', '/dir/b'])
})

test('workspaceOps: a failed Undo lookup does not report a successful deletion as failed', async () => {
  const api = { remove: async () => ({}), history: async () => { throw Error('offline') } }
  assert.deepEqual(await deleteEntries(api, [{ path: '/a' }]), [])
})

test('workspaceOps: a failed delete rejects and stops the later ones', async () => {
  const removed = []
  const api = {
    remove: async (p) => { if (p === '/b') throw new Error('boom'); removed.push(p) },
    trash: async () => { throw new Error('not reached') },
  }
  await assert.rejects(deleteEntries(api, [{ path: '/a' }, { path: '/b' }, { path: '/c' }]), /boom/)
  assert.deepEqual(removed, ['/a'])
})

const trash = [
  { rev: 9, files: 2, folders: 1, bytes: 30 },
  { rev: 7, files: 1, folders: 0, bytes: 5 },
]

test('workspaceOps: pending purges hide only their rows', () => {
  assert.deepEqual(visibleTrash(trash, new Set([9])).map(e => e.rev), [7])
  assert.equal(visibleTrash(trash, new Set()), trash)
})

test('workspaceOps: undoAll reverts the newest revision first and stops at a failure', async () => {
  const seen = []
  await undoAll({ undo: async (r) => { seen.push(r) } }, [3, 8, 5])
  assert.deepEqual(seen, [8, 5, 3])
  const later = []
  await assert.rejects(undoAll({ undo: async (r) => { if (r === 5) throw new Error('boom'); later.push(r) } }, [3, 8, 5]), /boom/)
  assert.deepEqual(later, [8])
})
