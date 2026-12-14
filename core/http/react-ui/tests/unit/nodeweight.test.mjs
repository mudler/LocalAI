import { test } from 'node:test'
import assert from 'node:assert/strict'
import { nodeWeightError, DEFAULT_NODE_WEIGHT } from '../../src/components/nodes/nodeWeight.js'

test('node weight: the default is 100', () => {
  assert.equal(DEFAULT_NODE_WEIGHT, 100)
})

test('node weight: whole numbers of 1 or more are valid', () => {
  for (const ok of ['1', '100', ' 250 ', 7]) assert.equal(nodeWeightError(ok), '', String(ok))
})

test('node weight: empty, zero, negative and fractional values are rejected', () => {
  for (const bad of ['', '  ', '0', '-3', '1.5', 'abc', '1e3', null, undefined]) {
    assert.notEqual(nodeWeightError(bad), '', String(bad))
  }
})
