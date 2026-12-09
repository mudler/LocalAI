import test from 'node:test'
import assert from 'node:assert/strict'
import { nextSort, ariaSort, stateRank, compareVersions, sortRows, bulkSummary, VIEWS, VIEW_KEY } from '../../src/components/addons/addonTableModel.js'

const tile = (id, app) => ({ id, app, title: id })
const facts = {}
const describe = (t) => facts[t.id] || {}
const titleOf = (t) => t.title

test('addon table: the views and the storage key', () => {
  assert.deepEqual(VIEWS, ['list', 'table'])
  assert.equal(VIEW_KEY, 'localai.addons.view')
})

test('addon table: a header click goes ascending, descending, then back to the list order', () => {
  let sort = nextSort(null, 'name')
  assert.deepEqual(sort, { key: 'name', dir: 'asc' })
  sort = nextSort(sort, 'name')
  assert.deepEqual(sort, { key: 'name', dir: 'desc' })
  assert.equal(nextSort(sort, 'name'), null)
  assert.deepEqual(nextSort({ key: 'name', dir: 'desc' }, 'version'), { key: 'version', dir: 'asc' })
})

test('addon table: aria-sort names only the sorted column', () => {
  const sort = { key: 'state', dir: 'desc' }
  assert.equal(ariaSort(sort, 'state'), 'descending')
  assert.equal(ariaSort({ key: 'state', dir: 'asc' }, 'state'), 'ascending')
  assert.equal(ariaSort(sort, 'name'), 'none')
  assert.equal(ariaSort(null, 'name'), 'none')
})

test('addon table: state rank puts a failure before a decision, an update and a running add-on', () => {
  const app = (extra) => tile('x', { state: 'running', ...extra })
  assert.equal(stateRank({ tile: tile('b') }), 7)
  assert.ok(stateRank({ tile: app(), attention: 'failed' }) < stateRank({ tile: app(), waitingApproval: true }))
  assert.ok(stateRank({ tile: app(), waitingApproval: true }) < stateRank({ tile: app(), needsSetup: true }))
  assert.ok(stateRank({ tile: app(), needsSetup: true }) < stateRank({ tile: app(), updateVersion: '1.1.0' }))
  assert.ok(stateRank({ tile: app(), updateVersion: '1.1.0' }) < stateRank({ tile: app() }))
  assert.ok(stateRank({ tile: app() }) < stateRank({ tile: tile('y', { state: 'stopped' }) }))
})

test('addon table: versions compare as numbers and an empty one is the lowest', () => {
  assert.ok(compareVersions('1.10.0', '1.9.0') > 0)
  assert.ok(compareVersions('1.0.0', '1.0.1') < 0)
  assert.equal(compareVersions('2.0.0', '2.0.0'), 0)
  assert.ok(compareVersions('', '0.0.1') < 0)
  assert.ok(compareVersions('0.0.1', undefined) > 0)
})

test('addon table: sorting is stable and does not change the input', () => {
  const rows = [tile('beta', { version: '1.10.0' }), tile('Alpha', { version: '1.9.0' }), tile('gamma', { version: '1.9.0' })]
  const copy = [...rows]
  const ctx = { describe, titleOf }
  assert.deepEqual(sortRows(rows, { key: 'name', dir: 'asc' }, ctx).map(t => t.id), ['Alpha', 'beta', 'gamma'])
  assert.deepEqual(sortRows(rows, { key: 'name', dir: 'desc' }, ctx).map(t => t.id), ['gamma', 'beta', 'Alpha'])
  assert.deepEqual(sortRows(rows, { key: 'version', dir: 'asc' }, ctx).map(t => t.id), ['Alpha', 'gamma', 'beta'])
  assert.equal(sortRows(rows, null, ctx), rows)
  assert.deepEqual(rows, copy)
})

test('addon table: the bulk summary counts rows by phase', () => {
  assert.deepEqual(bulkSummary({ a: { phase: 'done' }, b: { phase: 'failed' }, c: { phase: 'done' }, d: { phase: 'queued' } }), { total: 4, done: 2, failed: 1, working: 0, queued: 1 })
  assert.deepEqual(bulkSummary(null), { total: 0, done: 0, failed: 0, working: 0, queued: 0 })
})
