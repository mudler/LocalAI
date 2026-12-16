import test from 'node:test'
import assert from 'node:assert/strict'
import { isAssigned, memberCandidates, rowsByKind, sharedCount, withAssignment } from '../../src/utils/p2pGroups.js'

const matrix = {
  groups: [{ id: 'g1', name: 'Famiglia' }, { id: 'g2', name: 'Amici' }],
  rows: [
    { kind: 'federation', id: 'llama', name: 'llama', groups: [] },
    { kind: 'remote', id: 'r1', name: 'Home GPU', groups: ['g1', 'g2'] },
    { kind: 'agent', id: 'a1', name: 'Helper', groups: ['g2'] },
    { kind: 'remote', id: 'r2', name: 'Cloud', groups: [] },
  ],
}

test('p2pgroups: rows are grouped by kind in a fixed order', () => {
  assert.deepEqual(rowsByKind(matrix.rows).map(g => [g.kind, g.rows.length]), [['remote', 2], ['federation', 1], ['agent', 1]])
  assert.deepEqual(rowsByKind([{ kind: 'zeta' }, { kind: 'alpha' }, { kind: 'remote' }]).map(g => g.kind), ['remote', 'alpha', 'zeta'])
  assert.deepEqual(rowsByKind(undefined), [])
})

test('p2pgroups: a cell is on when the row lists the group', () => {
  assert.equal(isAssigned(matrix.rows[1], 'g1'), true)
  assert.equal(isAssigned(matrix.rows[0], 'g1'), false)
  assert.equal(isAssigned({ kind: 'remote', id: 'x' }, 'g1'), false)
  assert.equal(isAssigned(undefined, 'g1'), false)
})

test('p2pgroups: an assignment changes one cell and not the input', () => {
  const on = withAssignment(matrix, 'remote', 'r2', 'g1', true)
  assert.deepEqual(on.rows.find(r => r.id === 'r2').groups, ['g1'])
  assert.deepEqual(matrix.rows.find(r => r.id === 'r2').groups, [])
  const off = withAssignment(matrix, 'remote', 'r1', 'g1', false)
  assert.deepEqual(off.rows.find(r => r.id === 'r1').groups, ['g2'])
  const twice = withAssignment(on, 'remote', 'r2', 'g1', true)
  assert.deepEqual(twice.rows.find(r => r.id === 'r2').groups, ['g1'])
  assert.deepEqual(withAssignment(matrix, 'remote', 'nope', 'g1', true).rows, matrix.rows)
})

test('p2pgroups: a group counts what it shares', () => {
  assert.equal(sharedCount(matrix, 'g1'), 1)
  assert.equal(sharedCount(matrix, 'g2'), 2)
  assert.equal(sharedCount(undefined, 'g2'), 0)
})

test('p2pgroups: only devices and remotes can be members', () => {
  const out = memberCandidates([
    { id: '1', kind: 'device', status: 'active', peer_id: 'p1' },
    { id: '2', kind: 'remote', status: 'active', peer_id: 'p2' },
    { id: '3', kind: 'split', status: 'active', peer_id: 'p3' },
    { id: '4', kind: 'worker', status: 'active', peer_id: 'p4' },
    { id: '5', kind: 'device', status: 'revoked', peer_id: 'p5' },
  ])
  assert.deepEqual(out.map(d => d.id), ['1', '2'])
  assert.deepEqual(memberCandidates(null), [])
})
