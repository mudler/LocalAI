// The phases of a distributed cold load, in order, as the `state` of
// GET /api/models/{id}/load-status names them. Each phase has its own budget
// and its clock restarts when the next one starts.
export const LOAD_PHASES = ['pending', 'installing', 'staging', 'loading']

const num = (v) => (Number.isFinite(v) ? v : 0)

// loadPhaseView turns a load-status object into what the chat load card draws:
// the phase, the node, the percentage, the bytes of a transfer, and how long
// the phase has run against its budget. It returns null for anything that is
// not a running load (no status, a failed load, an unknown state).
//
// The percentage is the transfer while files stage, and the backend's own
// load progress while it loads, when the backend reports one. A backend that
// reports none shows no bar rather than a made-up one.
export function loadPhaseView(status, now = Date.now()) {
  if (!status || typeof status !== 'object') return null
  const phase = LOAD_PHASES.includes(status.state) ? status.state : null
  if (!phase) return null
  let progress = 0
  if (phase === 'staging') progress = num(status.progress)
  if (phase === 'loading' && Number.isFinite(status.load_progress)) progress = status.load_progress
  const started = Date.parse(status.phase_started_at)
  const elapsedSeconds = Number.isFinite(started) ? Math.max(0, Math.round((now - started) / 1000)) : null
  const budgetSeconds = num(status.phase_budget_seconds) > 0 ? status.phase_budget_seconds : null
  return {
    phase,
    node: typeof status.node === 'string' ? status.node : '',
    progress: Math.max(0, Math.min(100, progress)),
    sent: phase === 'staging' ? num(status.bytes_sent) : 0,
    total: phase === 'staging' ? num(status.total_bytes) : 0,
    elapsedSeconds,
    budgetSeconds,
    weightsRead: status.weights_read === true,
  }
}
