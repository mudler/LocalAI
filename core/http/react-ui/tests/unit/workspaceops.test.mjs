import test from 'node:test'
import assert from 'node:assert/strict'
import { deleteEntries, trashTotalsWithout, undoAll, visibleEntries, visibleTrash, withPaths } from '../../src/utils/workspaceOps.js'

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

test('workspaceOps: deleteEntries returns the undo revisions of the Trash, newest first', async () => {
  const removed = []
  const api = {
    remove: async (p) => { removed.push(p) },
    trash: async () => ({
      entries: [
        { rev: 9, paths: ['/b'] },
        { rev: 7, paths: ['/other'] },
        { rev: 5, paths: ['/a'] },
        { rev: 3, paths: ['/old'] },
      ],
    }),
  }
  const revs = await deleteEntries(api, [{ path: '/a' }, { path: '/b' }])
  assert.deepEqual(removed, ['/a', '/b'])
  assert.deepEqual(revs, [9, 5])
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

test('workspaceOps: hidden Trash entries leave the rows and the totals', () => {
  const hidden = new Set([9])
  assert.deepEqual(visibleTrash(trash, hidden).map(e => e.rev), [7])
  assert.deepEqual(trashTotalsWithout({ files: 3, folders: 1, bytes: 35 }, trash, hidden), { files: 1, folders: 0, bytes: 5 })
  assert.equal(visibleTrash(trash, new Set()), trash)
})

test('workspaceOps: totals never go below zero', () => {
  assert.deepEqual(trashTotalsWithout({ files: 1, folders: 0, bytes: 1 }, trash, new Set([9, 7])), { files: 0, folders: 0, bytes: 0 })
})

test('workspaceOps: undoAll reverts the newest revision first and stops at a failure', async () => {
  const seen = []
  await undoAll({ undo: async (r) => { seen.push(r) } }, [3, 8, 5])
  assert.deepEqual(seen, [8, 5, 3])
  const later = []
  await assert.rejects(undoAll({ undo: async (r) => { if (r === 5) throw new Error('boom'); later.push(r) } }, [3, 8, 5]), /boom/)
  assert.deepEqual(later, [8])
})
