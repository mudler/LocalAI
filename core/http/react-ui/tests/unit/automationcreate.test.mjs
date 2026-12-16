import assert from 'node:assert/strict'
import test from 'node:test'

import { keepFieldsBody } from '../../src/utils/automationDraft.js'
import { createAutomation } from '../../src/utils/automationState.js'

test('keeping the fields of a received request keeps the rest of the webhook', () => {
  const body = keepFieldsBody({
    id: 't1', name: 'Orders', prompt: 'Read it', kind: 'event', source: 'shop', event_type: 'order', enabled: true,
    matches: ['action=opened'], time_zone: 'Europe/Rome', daily_cap: 3, agent_id: 'ag', fields: [{ path: 'action', type: 'text' }],
  }, [{ path: 'action', type: 'number' }, { path: 'total', type: 'number' }])
  assert.equal(body.event_type, 'order')
  assert.equal(body.source, 'shop')
  assert.equal(body.time_zone, 'Europe/Rome')
  assert.deepEqual(body.conditions.map((c) => [c.path, c.op, c.value]), [['action', 'is', 'opened']])
  assert.deepEqual(body.fields.map((f) => [f.path, f.type]), [['action', 'text'], ['total', 'number']])
  assert.equal(body.daily_cap, 3)
  assert.equal(body.agent_id, 'ag')
  assert.equal('secret' in body, false)
})

test('a workflow that cannot be made leaves no trigger behind', async () => {
  const removed = []
  const apis = {
    create: async () => ({ id: 't1' }),
    remove: async (id) => { removed.push(id) },
  }
  await assert.rejects(createAutomation({}, async () => { throw new Error('no workflow') }, apis), /no workflow/)
  assert.deepEqual(removed, ['t1'])
})

test('a failed clean up still reports why the workflow was not made', async () => {
  const apis = { create: async () => ({ id: 't1' }), remove: async () => { throw new Error('gone') } }
  await assert.rejects(createAutomation({}, async () => { throw new Error('no workflow') }, apis), /no workflow/)
})
