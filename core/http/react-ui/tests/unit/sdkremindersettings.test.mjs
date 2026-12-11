import test from 'node:test'
import assert from 'node:assert/strict'
import { createHostSDK } from '../../src/addons/sdk.js'
import { remindersRequest } from '../../src/addons/remindersCalls.js'
import { asksFor, asksForSomething } from '../../src/addons/delegationCalls.js'
import { needsConfirm, undoCall } from '../../src/addons/delegationModel.js'

function make(language = 'it') {
  const controller = new AbortController()
  const calls = []
  const sdk = createHostSDK({
    addonId: 'notes', generation: 1, signal: controller.signal, pages: ['home'],
    host: {
      React: {}, language: () => language,
      api: { reminderSettings: async (call, signal) => { calls.push([remindersRequest(call), signal]); return { saved: true } } },
    },
  })
  return { sdk, calls, controller }
}

const setting = { atTime: true, leadMinutes: 30, summary: false, summaryAt: '08:00', zone: 'Europe/Rome' }

test('reminder settings are asked under the own ID of the add-on, and the host adds the language', async () => {
  const { sdk, calls } = make()
  await sdk.reminders.settings('r1')
  await sdk.reminders.saveSettings('r1', { ...setting, addonId: 'other', path: '/api/x', headers: { a: 'b' }, language: 'de', dismissed: true })
  await sdk.reminders.dismiss('r1')
  await sdk.reminders.test('r1')
  assert.deepEqual(calls.map(([r]) => [r.method, r.path]), [
    ['GET', '/api/addons/notes/reminders/r1'],
    ['PUT', '/api/addons/notes/reminders/r1'],
    ['PUT', '/api/addons/notes/reminders/r1'],
    ['POST', '/api/addons/notes/reminders/r1/test'],
  ])
  assert.deepEqual(calls[1][0].body, { ...setting, language: 'it' })
  assert.deepEqual(calls[2][0].body, { dismissed: true }, 'the server takes no other field with it')
  assert.equal(calls[0][0].headers['X-LocalAI-Confirm'], undefined)
  for (const [r] of calls.slice(1)) assert.equal(r.headers['X-LocalAI-Confirm'], 'notes')
})

test('reminder settings: a bad resource ID is refused before the host sees it', async () => {
  const { sdk, calls } = make()
  for (const id of ['', '../x', 'a/b', '.', 'a?b', 'x'.repeat(65), undefined]) {
    for (const run of [() => sdk.reminders.settings(id), () => sdk.reminders.saveSettings(id, setting), () => sdk.reminders.dismiss(id), () => sdk.reminders.test(id)]) {
      await assert.rejects(run, TypeError, String(id))
    }
  }
  assert.equal(calls.length, 0)
})

test('reminder settings: after a withdrawal every method rejects', async () => {
  const { sdk, calls, controller } = make()
  controller.abort()
  for (const run of [() => sdk.reminders.list(), () => sdk.reminders.skip('w', 'r'), () => sdk.reminders.settings('r1'), () => sdk.reminders.saveSettings('r1', setting), () => sdk.reminders.dismiss('r1'), () => sdk.reminders.test('r1')]) {
    await assert.rejects(run, /withdrawn/)
  }
  assert.equal(calls.length, 0)
})

test('a reminder-only add-on asks for the inbox and a connection', () => {
  const only = asksFor([], true)
  assert.equal(only.inbox, true)
  assert.equal(only.connection, true)
  assert.equal(only.reminderInbox, true)
  assert.equal(only.reminderConnection, true)
  assert.equal(asksForSomething([], true), true)
  assert.equal(asksForSomething([], false), false)
  // With messages of its own, the same ticks also allow those.
  const sends = asksFor(['connector.notify'], true)
  assert.equal(sends.inbox, false, 'the inbox stays the backup of its messages')
  assert.equal(sends.notifyInbox, true)
  assert.equal(sends.reminderInbox, false)
  assert.equal(sends.reminderConnection, false)
  assert.equal(Boolean(asksFor(['inbox.post']).reminderInbox), false)
})

test('a choice made for reminders only is confirmed by a save and never put back by an Undo', () => {
  const chosen = { delegation: 'd1', inbox: true, delegatedAgents: [] }
  assert.equal(needsConfirm(chosen, asksFor(['connector.notify'])), false)
  for (const flag of ['inboxRemindersOnly', 'connectionsRemindersOnly']) {
    const view = { ...chosen, [flag]: true }
    assert.equal(needsConfirm(view, asksFor(['connector.notify'])), true, flag)
    assert.equal(undoCall('notes', view, {}), null, flag)
  }
})
