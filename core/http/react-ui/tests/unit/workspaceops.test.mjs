import test from 'node:test'
import assert from 'node:assert/strict'
import { deleteEntries, visibleEntries, withPaths } from '../../src/utils/workspaceOps.js'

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
