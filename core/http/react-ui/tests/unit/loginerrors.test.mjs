// Which auth error codes the sign-in form translates. Pure data, no browser.
import test from 'node:test'
import assert from 'node:assert/strict'

const { knownAuthErrorKey } = await import('../../src/utils/loginerrors.js')

test('the user limit code maps to its translated text', () => {
  assert.equal(
    knownAuthErrorKey({ error: 'user_limit_reached', message: 'No places left' }),
    'login.errors.userLimit',
  )
})

test('other bodies have no mapping', () => {
  assert.equal(knownAuthErrorKey({ error: 'something else' }), null)
  assert.equal(knownAuthErrorKey({ error: { message: 'x' } }), null)
  assert.equal(knownAuthErrorKey({ message: 'x' }), null)
  assert.equal(knownAuthErrorKey(null), null)
})
