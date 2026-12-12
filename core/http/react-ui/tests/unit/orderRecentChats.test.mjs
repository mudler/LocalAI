import test from 'node:test'
import assert from 'node:assert/strict'
import { orderRecentChats } from '../../src/utils/groupRecentChats.js'

const ids = (list) => list.map(c => c.id)
const chat = (id, updatedAt, extra = {}) => ({ id, updatedAt, createdAt: updatedAt, ...extra })

test('an empty or missing list gives an empty list', () => {
  assert.deepEqual(orderRecentChats([]), [])
  assert.deepEqual(orderRecentChats(null), [])
})

test('orders by last activity, most recent first, without changing the input', () => {
  const input = [chat('old', 1), chat('new', 3), chat('mid', 2)]
  assert.deepEqual(ids(orderRecentChats(input)), ['new', 'mid', 'old'])
  assert.deepEqual(ids(input), ['old', 'new', 'mid'])
})

test('running chats are pinned above all others, then by activity', () => {
  const input = [chat('new', 9), chat('runOld', 1, { running: true }), chat('runNew', 5, { running: true }), chat('mid', 4)]
  assert.deepEqual(ids(orderRecentChats(input)), ['runNew', 'runOld', 'new', 'mid'])
})

test('chats without activity fall back to age, newest created first', () => {
  const input = [
    { id: 'a', createdAt: 1 }, { id: 'b', createdAt: 3 }, { id: 'c', createdAt: 2 }, { id: 'active', updatedAt: 5, createdAt: 0 },
  ]
  assert.deepEqual(ids(orderRecentChats(input)), ['active', 'b', 'c', 'a'])
})

test('ties on activity break by age', () => {
  const input = [{ id: 'x', updatedAt: 5, createdAt: 1 }, { id: 'y', updatedAt: 5, createdAt: 2 }]
  assert.deepEqual(ids(orderRecentChats(input)), ['y', 'x'])
})
