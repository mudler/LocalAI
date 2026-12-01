// A model delete is a gallery job. The server answers the delete call at once
// with the job ID, and the job waits in the queue while other model operations
// (a download, for example) use the slots. Until it runs, the files stay on
// disk. So the outcome of a delete is read from the job, not from the answer
// of the call: "deleted" only when the job ran, "queued" while it waits, and
// the error of a job that failed.

// How long to watch the job before reporting it as queued. A delete with a
// free slot starts at once; one that still waits after this is behind other
// operations.
export const DELETE_SETTLE_MS = 1500
const POLL_MS = 300

// classifyDeleteJob maps one /models/jobs status to
// { state: 'queued' | 'running' | 'done' | 'failed', message }.
export function classifyDeleteJob(data) {
  if (!data) return { state: 'running', message: '' }
  if (data.cancelled) return { state: 'failed', message: data.message || 'cancelled' }
  let message = ''
  if (typeof data.error === 'string') message = data.error
  else if (data.error?.message) message = data.error.message
  else if (typeof data.message === 'string' && data.message.startsWith('error:')) message = data.message.slice(6).trim()
  if (message) return { state: 'failed', message }
  if (data.processed) return { state: 'done', message: '' }
  if (data.phase === 'queued') return { state: 'queued', message: '' }
  return { state: 'running', message: '' }
}

const wait = ms => new Promise(resolve => setTimeout(resolve, ms))

// deleteModel sends the delete and watches its job for a short while. It
// resolves with { state: 'queued' | 'running' | 'done', jobId } and rejects
// with the error of a job that failed. A status that cannot be read is not an
// error: the delete was accepted, and the Activity page follows it.
export async function deleteModel(name, { remove, getStatus, settleMs = DELETE_SETTLE_MS, pollMs = POLL_MS, sleep = wait }) {
  const answer = await remove(name)
  const jobId = answer?.uuid || answer?.id || ''
  if (!jobId) return { state: 'done', jobId }
  let last = { state: 'running', message: '' }
  for (let waited = 0; ; waited += pollMs) {
    try {
      last = classifyDeleteJob(await getStatus(jobId))
    } catch {
      return { state: last.state, jobId }
    }
    if (last.state === 'failed') throw new Error(last.message)
    if (last.state === 'done' || waited >= settleMs) return { state: last.state, jobId }
    await sleep(pollMs)
  }
}
