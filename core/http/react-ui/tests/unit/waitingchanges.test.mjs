import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { waitingRows } from '../../src/utils/waitingChanges.js'

const now = Date.parse('2026-12-02T12:00:00Z')
const p = (extra = {}) => ({ id: 'p1', addonId: 'nfon', state: 'pending', digest: 'sha256:1', expiresAt: '2026-12-02T12:04:00Z', ...extra })

test('waiting changes: only a pending change that can still be decided is listed', () => {
  assert.deepEqual(waitingRows({ proposals: [p()] }, now).map(x => x.id), ['p1'])
  assert.deepEqual(waitingRows({ proposals: [
    p({ id: 'expired', expiresAt: '2026-12-02T11:59:00Z' }),
    p({ id: 'applied', state: 'applied' }),
    p({ id: 'blocked', blocked: true }),
    p({ id: 'no-digest', digest: '' }),
    p({ id: '../confirm' }),
    p({ id: 'no-addon', addonId: '' }),
    null,
  ] }, now), [])
  assert.deepEqual(waitingRows(undefined, now), [])
  assert.deepEqual(waitingRows([p()], now), [], 'the route answers {proposals: [...]}, never a bare list')
})

// The answer of the real route, written by the server test
// (core/http/endpoints/addons/proposals_test.go, UPDATE_FIXTURES=1): a
// waiting change the route lists must be a row here.
test('waiting changes: the answer of GET /api/addons/proposals?state=pending is listed', () => {
  const answer = JSON.parse(readFileSync(new URL('./fixtures/pending-proposals.json', import.meta.url), 'utf8'))
  const first = answer.proposals[0]
  const rows = waitingRows(answer, Date.parse(first.createdAt))
  assert.deepEqual(rows.map(x => x.id), answer.proposals.map(x => x.id))
  assert.equal(rows[0].addonId, first.addonId)
})
