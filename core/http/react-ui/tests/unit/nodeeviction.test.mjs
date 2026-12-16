import test from 'node:test'
import assert from 'node:assert/strict'
import {
  EVICTION_MODES, canEditEviction, clusterEviction, effectKey, evictionBody, evictionCounts, evictionOf, reasonKey,
} from '../../src/components/nodes/nodeEviction.js'

const node = (allowed, source, name = 'n') => ({ id: name, name, distributed_memory_eviction: { allowed, source } })

test('node eviction: the four values of the list, their words, tone and icon', () => {
  assert.deepEqual(
    [evictionOf(node(true, 'cluster')), evictionOf(node(true, 'override')), evictionOf(node(false, 'override')), evictionOf(node(false, 'cluster'))]
      .map(v => [v.labelKey, v.tone, v.icon]),
    [
      ['eviction.value.allowedCluster', 'neutral', 'swap'],
      ['eviction.value.allowedNode', 'accent', 'swap'],
      ['eviction.value.neverNode', 'accent', 'lock'],
      ['eviction.value.neverCluster', 'neutral', 'lock'],
    ],
  )
})

test('node eviction: the control shows the admin choice; a default or worker value reads as Inherit', () => {
  assert.equal(evictionOf(node(true, 'override')).mode, 'allow')
  assert.equal(evictionOf(node(false, 'override')).mode, 'never')
  assert.equal(evictionOf(node(true, 'cluster')).mode, 'inherit')
  assert.equal(evictionOf(node(false, 'default')).mode, 'inherit')
  // The worker sets it itself: set on the node, not chosen by an admin.
  const worker = evictionOf(node(true, 'worker'))
  assert.equal(worker.mode, 'inherit')
  assert.equal(worker.own, true)
  assert.equal(worker.labelKey, 'eviction.value.allowedNode')
})

test('node eviction: a node without the field follows the cluster and is not allowed', () => {
  const v = evictionOf({ id: 'x', name: 'x' })
  assert.deepEqual([v.allowed, v.source, v.mode, v.labelKey], [false, 'cluster', 'inherit', 'eviction.value.neverCluster'])
})

test('node eviction: the three choices and what Inherit sends', () => {
  assert.deepEqual(EVICTION_MODES, ['inherit', 'allow', 'never'])
  assert.deepEqual(evictionBody('inherit'), { distributed_memory_eviction: 'inherit' })
  assert.deepEqual(evictionBody('allow'), { distributed_memory_eviction: 'allow' })
})

test('node eviction: the sentence that gives the reason depends on the source and on the cluster switch', () => {
  assert.equal(reasonKey(node(false, 'cluster'), false), 'eviction.why.inheritOff')
  assert.equal(reasonKey(node(true, 'cluster'), true), 'eviction.why.inheritOn')
  assert.equal(reasonKey(node(true, 'override'), false), 'eviction.why.allowOff')
  assert.equal(reasonKey(node(false, 'override'), true), 'eviction.why.neverOn')
  assert.equal(reasonKey(node(false, 'override'), null), 'eviction.why.neverUnknown')
  assert.equal(reasonKey(node(true, 'worker'), false), 'eviction.why.workerAllow')
  assert.equal(effectKey(node(true, 'cluster')), 'eviction.what.allowed')
  assert.equal(effectKey(node(false, 'override')), 'eviction.what.never')
})

test('node eviction: the cluster switch comes from the settings, else from a node that follows it', () => {
  assert.equal(clusterEviction({ distributed_memory_eviction: true }, []), true)
  assert.equal(clusterEviction({ distributed_memory_eviction: false }, [node(true, 'cluster')]), false)
  assert.equal(clusterEviction(null, [node(true, 'override'), node(true, 'cluster')]), true)
  assert.equal(clusterEviction(null, [node(true, 'override')]), null)
  assert.equal(clusterEviction(undefined, []), null)
})

test('node eviction: counts of nodes that follow, always allow and never do it', () => {
  const nodes = [node(false, 'cluster'), node(true, 'cluster'), node(true, 'override'), node(false, 'override'), node(false, 'override'), node(true, 'worker')]
  assert.deepEqual(evictionCounts(nodes), { follow: 2, allow: 2, never: 2, override: 4 })
  assert.deepEqual(evictionCounts(undefined), { follow: 0, allow: 0, never: 0, override: 0 })
})

test('node eviction: only an administrator can change it', () => {
  assert.equal(canEditEviction(true), true)
  assert.equal(canEditEviction(false), false)
  assert.equal(canEditEviction(undefined), false)
})
