// Transient SSE state only: usage describes a different point in time and
// cannot identify the worker currently generating. A turn can make many calls.
export function inferenceCall(state, kind, e = {}) {
  if (kind === 'turn_start') return { run: e.run_id, calls: [] }
  if (kind === 'stop') return { closed: true }
  if (kind === 'resync') return null
  if (kind === 'turn_end') return { closed: true, node: state?.finished ? state.node : null, finished: true }
  if (kind === 'error') return { ...state, node: null, call: null }
  if (kind === 'disconnect') return state?.finished ? state : { ...state, node: null }

  const { run_id: run, call_id: call } = e
  if (!run || !call || state?.closed || (state?.run && state.run !== run)) return state
  if (kind === 'inference_started') {
    const calls = state?.calls || []
    if (calls.includes(call)) return state
    return { run, call, calls: [...calls, call] }
  }
  if (state?.call !== call || state.finished) return state
  if (kind === 'inference_routed' && !state.node && typeof e.node === 'string' && e.node.trim()) return { ...state, node: e.node }
  if (kind === 'inference_finished') return { ...state, node: e.success === true ? state.node : null, finished: true }
  return state
}
