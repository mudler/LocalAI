import test from 'node:test'
import assert from 'node:assert/strict'
import { waitingRows } from '../../src/utils/waitingChanges.js'

const now = Date.parse('2026-12-02T12:00:00Z')
const p = (extra = {}) => ({ id: 'p1', addonId: 'nfon', state: 'pending', digest: 'sha256:1', expiresAt: '2026-12-02T12:04:00Z', ...extra })

test('waiting changes: only a pending change that can still be decided is listed', () => {
  assert.deepEqual(waitingRows([p()], now).map(x => x.id), ['p1'])
  assert.deepEqual(waitingRows([
    p({ id: 'expired', expiresAt: '2026-12-02T11:59:00Z' }),
    p({ id: 'applied', state: 'applied' }),
    p({ id: 'blocked', blocked: true }),
    p({ id: 'no-digest', digest: '' }),
    p({ id: '../confirm' }),
    p({ id: 'no-addon', addonId: '' }),
    null,
  ], now), [])
  assert.deepEqual(waitingRows(undefined, now), [])
  assert.deepEqual(waitingRows({ proposals: [p()] }, now), [], 'only the list form of the route is read')
})
