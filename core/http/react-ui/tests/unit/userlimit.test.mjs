// What the Users header shows about the account limit. Pure data, no browser.
import test from 'node:test'
import assert from 'node:assert/strict'

const { userLimitView } = await import('../../src/utils/access.js')

test('no limit shows nothing', () => {
  assert.equal(userLimitView({ max: 0, used: 7 }), null)
  assert.equal(userLimitView(null), null)
  assert.equal(userLimitView({}), null)
})

test('a limit with free places shows used of max', () => {
  assert.deepEqual(userLimitView({ max: 10, used: 7 }), { used: 7, max: 10, full: false })
})

test('the last place taken, or more, is full', () => {
  assert.equal(userLimitView({ max: 10, used: 10 }).full, true)
  assert.equal(userLimitView({ max: 3, used: 5 }).full, true)
})
