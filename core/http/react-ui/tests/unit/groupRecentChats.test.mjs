import test from 'node:test'
import assert from 'node:assert/strict'
import { groupRecentChats } from '../../src/utils/groupRecentChats.js'

const chats = ['b', '', 'a', 'gone', 'b'].map((projectId, id) => ({ projectId, id }))
const projects = ['a', 'b', 'empty'].map(id => ({ id, name: 'Work' }))

test('groups the supplied recent rows by home ID, retaining recency and skipping empty projects', () => {
  const groups = groupRecentChats(chats, projects)
  assert.deepEqual(groups.map(g => [g.id, g.name, g.chats.map(c => c.id)]), [
    ['b', 'Work', [0, 4]], [null, undefined, [1, 3]], ['a', 'Work', [2]],
  ])
  assert.deepEqual(groupRecentChats([], projects), [])
})

test('resolves current names and distinguishes loading from deletion', () => {
  assert.equal(groupRecentChats(chats, null)[0].id, 'b')
  assert.equal(groupRecentChats(chats, [{ id: 'b', name: 'Renamed' }])[0].name, 'Renamed')
  assert.deepEqual(groupRecentChats(chats, []), [{ id: null, name: undefined, chats }])
})
