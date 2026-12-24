import test from 'node:test'
import assert from 'node:assert/strict'
import { modelEditorPath, modelLogsPath, modelPath, replicaLogsPath, rulePath, splitPath, workerPath } from './entityLinks.js'

test('entity paths encode names that hold a slash', () => {
  assert.equal(modelPath('org/name@v1'), '/app/models/org%2Fname%40v1')
  assert.equal(modelEditorPath('a b'), '/app/model-editor/a%20b')
  assert.equal(modelLogsPath('org/m'), '/app/backend-logs/org%2Fm')
  assert.equal(rulePath('org/m'), '/app/scheduling?rule=org%2Fm')
})

test('worker paths carry the tab and the replica', () => {
  assert.equal(workerPath('n1'), '/app/nodes/n1')
  assert.equal(workerPath('n1', 'history'), '/app/nodes/n1?tab=history')
  assert.equal(splitPath('n/1'), '/app/nodes/split/n%2F1')
  assert.equal(replicaLogsPath('n1', 'm'), '/app/node-backend-logs/n1/m%230')
  assert.equal(replicaLogsPath('n1', 'm', 2), '/app/node-backend-logs/n1/m%232')
})
