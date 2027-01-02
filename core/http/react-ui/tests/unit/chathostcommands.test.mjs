import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { canToggle, draftChoiceToSave, errorKey, hostCommandsMode, withDraftChoice } from '../../src/utils/chatHostCommands.js'

const view = (over = {}) => ({ loaded: true, available: true, allowed: true, selected: false, active: false, ...over })

test('host commands: the row shows only when a sandbox serves the user', () => {
  assert.equal(hostCommandsMode(view()), 'row')
  assert.equal(hostCommandsMode(view({ available: false })), 'hidden')
  assert.equal(hostCommandsMode(view({ loaded: false })), 'hidden')
  assert.equal(hostCommandsMode(null), 'hidden')
})

test('host commands: a person who may not turn it on can still turn it off', () => {
  assert.equal(canToggle(view()), true)
  assert.equal(canToggle(view({ allowed: false })), false)
  assert.equal(canToggle(view({ allowed: false, selected: true })), true)
})

test('host commands: error keys follow the server error type', () => {
  const e = (type, status = 409) => ({ status, body: { error: { type } } })
  assert.equal(errorKey(e('host_commands_off')), 'offError')
  assert.equal(errorKey(e('host_commands_no_sandbox')), 'noSandboxError')
  assert.equal(errorKey(e('host_commands_chat')), 'chatError')
  assert.equal(errorKey(e('authorization_error', 403)), 'adminError')
  assert.equal(errorKey({}), '')
})

test('host commands: a draft keeps the pick only when the server allows it', () => {
  assert.equal(withDraftChoice(view(), true).selected, true)
  assert.equal(withDraftChoice(view({ allowed: false }), true).selected, false)
  assert.equal(draftChoiceToSave(view(), true), true)
  assert.equal(draftChoiceToSave(view(), false), false)
  assert.equal(draftChoiceToSave(view({ allowed: false }), true), false)
  assert.equal(draftChoiceToSave(view({ available: false }), true), false)
})

test('host commands: every locale has the keys of the row', () => {
  const dir = new URL('../../public/locales/', import.meta.url)
  const keys = Object.keys(JSON.parse(readFileSync(new URL('en/chats.json', dir), 'utf8')).hostCommands)
  assert.ok(keys.includes('warning'))
  for (const loc of readdirSync(dir)) {
    const got = JSON.parse(readFileSync(new URL(`${loc}/chats.json`, dir), 'utf8')).hostCommands
    assert.deepEqual(Object.keys(got || {}), keys, loc)
  }
})
