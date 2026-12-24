import test from 'node:test'
import assert from 'node:assert/strict'
import { loadPins, planForAll, planMove, planToggle } from '../../src/utils/pinStore.js'

const failure = (status) => Object.assign(new Error(`request failed with ${status}`), { status })

// A server with the three lists. `down` names the reads that fail.
function server({ pinIds = [], globalIds = [], dismissedIds = [], down = [] } = {}) {
  const lists = { pinIds, globalIds, dismissedIds }
  const broken = new Set(down)
  const read = (name, value) => async () => {
    if (broken.has(name)) throw failure(503)
    return value()
  }
  return {
    broken,
    listBuiltin: read('builtin', () => []),
    listPins: read('pinIds', () => [...lists.pinIds]),
    listGlobal: read('globalIds', () => [...lists.globalIds]),
    listDismissed: read('dismissedIds', () => [...lists.dismissedIds]),
  }
}

for (const down of [['globalIds'], ['dismissedIds'], ['globalIds', 'dismissedIds']]) {
  test(`a failed ${down.join(' and ')} read keeps the own pins`, async () => {
    const got = await loadPins(server({ pinIds: ['a', 'b'], globalIds: ['c'], down }))
    assert.deepEqual(got.pinIds, ['a', 'b'])
    // Pins for everyone without the dismissals would bring back a removed one.
    assert.deepEqual(got.globalIds, [])
    assert.deepEqual(got.dismissedIds, [])
    assert.deepEqual(got.read, { pinIds: true, globalIds: false, dismissedIds: false })
  })
}

test('loadPins fails when the own pins cannot be read', async () => {
  await assert.rejects(loadPins(server({ down: ['pinIds'] })))
})

test('a press with the own pins unread reads them first and keeps them', async () => {
  const unread = { pinIds: [], globalIds: [], dismissedIds: [], read: {} }
  const got = await planToggle(server({ pinIds: ['a', 'b'] }), unread, 'c')
  assert.deepEqual(got.steps, [['pinIds', ['a', 'b', 'c']]])
})

test('a press writes nothing when the own pins still cannot be read', async () => {
  const unread = { pinIds: [], globalIds: [], dismissedIds: [], read: {} }
  await assert.rejects(planToggle(server({ down: ['pinIds'] }), unread, 'c'))
})

test('a press never removes a pin that the person asked to add', async () => {
  const unread = { pinIds: [], globalIds: [], dismissedIds: [], read: {} }
  const got = await planToggle(server({ pinIds: ['a'] }), unread, 'a')
  assert.deepEqual(got.steps, [])
  assert.deepEqual(got.lists.pinIds, ['a'])
})

test('with the lists for everyone unread, a press writes only the own pins', async () => {
  const api = server({ pinIds: ['a'], globalIds: ['b'], down: ['globalIds', 'dismissedIds'] })
  const lists = await loadPins(api)
  const got = await planToggle(api, lists, 'a')
  assert.deepEqual(got.steps, [['pinIds', []]])
})

test('pin for everyone adds to the list as the server has it now', async () => {
  const got = await planForAll(server({ globalIds: ['other'] }), { globalIds: [] }, 'a')
  assert.deepEqual([got.globalIds, got.write, got.full], [['other'], ['other', 'a'], false])
})

test('unpin for everyone keeps what another administrator pinned', async () => {
  const got = await planForAll(server({ globalIds: ['a', 'other'] }), { globalIds: ['a'] }, 'a')
  assert.deepEqual(got.write, ['other'])
})

test('pin for everyone writes nothing when the list cannot be read, or has it already', async () => {
  await assert.rejects(planForAll(server({ down: ['globalIds'] }), { globalIds: [] }, 'a'))
  assert.equal((await planForAll(server({ globalIds: ['a'] }), { globalIds: [] }, 'a')).write, null)
})

test('pin for everyone stops at eight', async () => {
  const eight = Array.from({ length: 8 }, (_, i) => `p${i}`)
  assert.equal((await planForAll(server({ globalIds: eight }), { globalIds: [] }, 'a')).full, true)
})

test('a move reads the own pins first when they are unread', async () => {
  const unread = { pinIds: [], globalIds: [], dismissedIds: [], read: {} }
  const got = await planMove(server({ pinIds: ['a', 'b'] }), unread, 'b', -1)
  assert.deepEqual(got.ids, ['b', 'a'])
})

// Admin pins on screen without the dismissals would bring back a removed one.
test('pin for everyone does nothing while the dismissals cannot be read', async () => {
  const api = server({ globalIds: ['b'], down: ['dismissedIds'] })
  await assert.rejects(planForAll(api, await loadPins(api), 'a'))
})
