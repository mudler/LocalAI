import test from 'node:test'
import assert from 'node:assert/strict'
import { classifyDeleteJob, deleteModel } from '../../src/utils/modelDelete.js'

test('model delete: a job status reads as queued, running, done or failed', () => {
  assert.equal(classifyDeleteJob({ phase: 'queued', processed: false, deletion: true }).state, 'queued')
  assert.equal(classifyDeleteJob({ phase: 'deleting', processed: false }).state, 'running')
  assert.equal(classifyDeleteJob({ processed: true, deletion: true }).state, 'done')
  assert.deepEqual(classifyDeleteJob({ processed: true, error: 'model is in use' }), { state: 'failed', message: 'model is in use' })
  assert.equal(classifyDeleteJob({ processed: true, cancelled: true }).state, 'failed')
  assert.equal(classifyDeleteJob(null).state, 'running')
})

// A fake job: the statuses it answers, one per poll, the last one repeated.
function job(...statuses) {
  let i = 0
  const calls = []
  return {
    calls,
    remove: async name => { calls.push(`delete ${name}`); return { uuid: 'job-1', status: '/models/jobs/job-1' } },
    getStatus: async id => { calls.push(`status ${id}`); return statuses[Math.min(i++, statuses.length - 1)] },
  }
}
const instant = { settleMs: 600, pollMs: 300, sleep: async () => {} }

test('model delete: a delete that waits behind a download is reported as queued, not deleted', async () => {
  const j = job({ phase: 'queued', processed: false, deletion: true })
  const result = await deleteModel('big-model', { ...j, ...instant })
  assert.deepEqual(result, { state: 'queued', jobId: 'job-1' })
  assert.equal(j.calls[0], 'delete big-model')
})

test('model delete: a delete that starts and ends at once is done', async () => {
  const j = job({ phase: 'queued', processed: false }, { processed: true, deletion: true })
  assert.deepEqual(await deleteModel('m', { ...j, ...instant }), { state: 'done', jobId: 'job-1' })
})

test('model delete: a delete job that fails rejects with its error', async () => {
  const j = job({ processed: true, error: 'permission denied' })
  await assert.rejects(deleteModel('m', { ...j, ...instant }), /permission denied/)
})

test('model delete: a status that cannot be read keeps the accepted delete', async () => {
  const j = job()
  j.getStatus = async () => { throw new Error('404') }
  assert.deepEqual(await deleteModel('m', { ...j, ...instant }), { state: 'running', jobId: 'job-1' })
})
