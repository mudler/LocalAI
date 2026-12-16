// The phases of a distributed cold load, in order, as the `state` of
// GET /api/models/{id}/load-status names them. Each phase has its own budget
// and its clock restarts when the next one starts.
export const LOAD_PHASES = ['pending', 'installing', 'staging', 'loading']

const num = (v) => (Number.isFinite(v) ? v : 0)

// loadPhaseView turns a load-status object into what the chat load card draws:
// the phase, the node, the percentage, the bytes of a transfer, and the
// budget of the phase. It returns null for anything that is
// not a running load (no status, a failed load, an unknown state).
//
// The percentage is the transfer while files stage, and the backend's own
// load progress while it loads, when the backend reports one. A backend that
// reports none shows no bar rather than a made-up one.
export function loadPhaseView(status) {
  if (!status || typeof status !== 'object') return null
  const phase = LOAD_PHASES.includes(status.state) ? status.state : null
  if (!phase) return null
  let progress = 0
  if (phase === 'staging') progress = num(status.progress)
  if (phase === 'loading' && Number.isFinite(status.load_progress)) progress = status.load_progress
  const budgetSeconds = num(status.phase_budget_seconds) > 0 ? status.phase_budget_seconds : null
  return {
    phase,
    node: typeof status.node === 'string' ? status.node : '',
    progress: Math.max(0, Math.min(100, progress)),
    sent: phase === 'staging' ? num(status.bytes_sent) : 0,
    total: phase === 'staging' ? num(status.total_bytes) : 0,
    budgetSeconds,
    weightsRead: status.weights_read === true,
  }
}

// loadStatusPollEnabled says whether the chat asks for the load status while
// a reply waits. Cold-load jobs exist only on a distributed server
// (`distributed` in /api/features); any other server answers 404 to every
// poll, so it is not asked at all. Until /api/features answers, it is not
// asked either.
export function loadStatusPollEnabled(features, running, warm) {
  return features?.distributed === true && Boolean(running) && !warm
}

// How many 404s in a row, with no load seen yet, stop the polling of one reply
// wait. One is not enough: the first poll can run before the server claimed
// the load.
export const LOAD_STATUS_MAX_MISSES = 2

// loadStatusPollStart is the polling state at the start of a reply wait.
export function loadStatusPollStart() {
  return { seen: false, misses: 0, stopped: false }
}

// loadStatusPollStep folds one poll outcome ({ status } or { error }) into the
// polling state. It is the second guard after loadStatusPollEnabled: on a
// distributed server a 404 means no load runs, so polling stops after a load
// ended or after a few 404s with no load. Other failures are transient and
// keep polling.
export function loadStatusPollStep(state, { status, error } = {}) {
  if (!error) return { seen: state.seen || Boolean(status), misses: 0, stopped: false }
  if (error.status !== 404) return { ...state, stopped: false }
  const misses = state.misses + 1
  return { ...state, misses, stopped: state.seen || misses >= LOAD_STATUS_MAX_MISSES }
}
