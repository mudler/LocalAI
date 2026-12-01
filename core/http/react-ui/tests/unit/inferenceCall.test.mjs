import test from 'node:test'
import assert from 'node:assert/strict'
import { inferenceCall, nodeLabel } from '../../src/utils/inferenceCall.js'

const a = { run_id: 'r1', call_id: 'a' }
const b = { ...a, call_id: 'b' }
const start = (s, call = a) => inferenceCall(s, 'inference_started', call)
const route = (s, call = a, node = 'worker') => inferenceCall(s, 'inference_routed', { ...call, node })
const finish = (s, call = a, success = true) => inferenceCall(s, 'inference_finished', { ...call, success })

test('inference accepts only the current run and call, including replayed starts', () => {
  const run = inferenceCall(null, 'turn_start', a)
  assert.equal(start(run, { ...a, run_id: 'old' }), run)
  const first = route(start(run))
  const second = start(first, b)
  assert.ok(!second.node)
  assert.equal(start(second), second)
  assert.equal(finish(second), second)
  assert.equal(route(second), second)
  assert.equal(route(second, { ...b, run_id: 'old' }), second)
  const live = route(second, b, 'next')
  assert.equal(route(live, b, 'other'), live)
  const ended = inferenceCall(finish(live, b), 'turn_end')
  assert.equal(ended.node, 'next')
  assert.equal(route(ended, b), ended)
  assert.equal(start(ended), ended)
})

test('no attribution without both a matching start and a disclosed ID', () => {
  assert.equal(route(null), null)
  assert.equal(start(null, { call_id: 'a' }), null)
  assert.equal(start(null, { run_id: 'r1' }), null)
  const call = start(null)
  for (const node of [null, '', '  ', 23]) assert.equal(route(call, a, node), call)
  assert.ok(!finish(call).node)
})

test('failure, stop, lost replay and incomplete turns cannot become retrospective', () => {
  const call = route(start(null))
  const failed = finish(call, a, false)
  for (const cleared of [failed, ...['stop', 'resync', 'error', 'turn_end'].map(k => inferenceCall(call, k))]) {
    assert.ok(!finish(route(cleared))?.node)
  }
  assert.ok(!finish(inferenceCall(call, 'disconnect')).node)
  assert.ok(!start(failed, b).node)
})

test('after resync a replayed end closes only its named run', () => {
  const reset = inferenceCall(route(start(null)), 'resync')
  const closed = inferenceCall(reset, 'turn_end', a)
  assert.equal(start(closed, a), closed)
  const next = { ...a, run_id: 'r2' } // call IDs may repeat in another run
  assert.equal(route(closed, next), closed)
  const live = route(start(closed, next), next, 'worker-B')
  assert.equal(live.node, 'worker-B')
  assert.equal(inferenceCall(live, 'turn_end', a), live)
  assert.equal(inferenceCall(finish(live, next), 'turn_end', next).node, 'worker-B')
})

test('the node name travels with the node and is cleared with it', () => {
  const named = inferenceCall(start(null), 'inference_routed', { ...a, node: 'id-1', node_name: ' gpu-box ' })
  assert.equal(named.node, 'id-1')
  assert.equal(named.nodeName, 'gpu-box')
  const ended = inferenceCall(finish(named), 'turn_end', a)
  assert.equal(ended.nodeName, 'gpu-box')
  assert.equal(finish(named, a, false).nodeName, null)
  assert.equal(inferenceCall(named, 'error').nodeName, null)
  assert.equal(inferenceCall(named, 'disconnect').nodeName, null)
  for (const node_name of [undefined, '', '  ', 7]) {
    assert.equal(inferenceCall(start(null), 'inference_routed', { ...a, node: 'id-1', node_name }).nodeName, null)
  }
})

test('a node reads as its name, or a short ID when the name is not known', () => {
  assert.equal(nodeLabel('3f2a9c1e-0b7d-4e55-9a10-6c2d8e4f7b31', 'gpu-box'), 'gpu-box')
  assert.equal(nodeLabel('3f2a9c1e-0b7d-4e55-9a10-6c2d8e4f7b31', null), '3f2a9c1e')
  assert.equal(nodeLabel('worker-1'), 'worker-1')
  assert.equal(nodeLabel(null), '')
})
