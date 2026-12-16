// Transient SSE state only: usage describes a different point in time and
// cannot identify the worker currently generating. A turn can make many calls.
export function inferenceCall(state, kind, e = {}) {
  if (kind === 'turn_start') return { run: e.run_id, calls: [] }
  if (kind === 'stop') return { run: state?.run, closed: true }
  if (kind === 'resync') return null
  if (kind === 'turn_end') {
    if (state?.run && e.run_id && state.run !== e.run_id) return state
    const kept = state?.finished && state.node
    return { run: e.run_id || state?.run, closed: true, node: kept ? state.node : null, nodeName: kept ? state.nodeName : null, finished: true }
  }
  if (kind === 'error') return { ...state, node: null, nodeName: null, call: null }
  if (kind === 'disconnect') return state?.finished ? state : { ...state, node: null, nodeName: null }

  const { run_id: run, call_id: call } = e
  if (!run || !call) return state
  if (state?.closed) {
    // A replay can end A before we see any event from B. A's end rejects
    // late starts for A, not a confirmed first call of a different run.
    if (kind !== 'inference_started' || run === state.run) return state
    return { run, call, calls: [call] }
  }
  if (state?.run && state.run !== run) return state
  if (kind === 'inference_started') {
    const calls = state?.calls || []
    if (calls.includes(call)) return state
    return { run, call, calls: [...calls, call] }
  }
  if (state?.call !== call || state.finished) return state
  if (kind === 'inference_routed' && !state.node && typeof e.node === 'string' && e.node.trim()) {
    // node is the ID, for the link; node_name is what a person reads. An
    // older server, or a node the registry no longer has, sends no name.
    const name = typeof e.node_name === 'string' && e.node_name.trim() ? e.node_name.trim() : null
    return { ...state, node: e.node, nodeName: name }
  }
  if (kind === 'inference_finished') {
    const ok = e.success === true
    return { ...state, node: ok ? state.node : null, nodeName: ok ? state.nodeName : null, finished: true }
  }
  return state
}

// nodeLabel is what the chat shows for a node: its name, or a short form of the
// ID when the name is not known. Node IDs are UUIDs, too long to read.
export function nodeLabel(id, name) {
  if (name) return name
  const s = String(id ?? '')
  return s.length > 12 ? s.slice(0, 8) : s
}
