// A text that was read in part must not reach an editor that saves it back.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isPartialRead } from '../../src/utils/partialRead.js'

test('partialread: a range that stops before the end of the file is a part', () => {
  assert.equal(isPartialRead(206, 'bytes 0-65535/107500'), true)
})

test('partialread: a range that covers the file is the whole file', () => {
  assert.equal(isPartialRead(206, 'bytes 0-99/100'), false)
  assert.equal(isPartialRead(200, null), false)
})

test('partialread: a 206 with no readable length counts as a part', () => {
  assert.equal(isPartialRead(206, null), true)
  assert.equal(isPartialRead(206, 'bytes 0-99/*'), true)
})
