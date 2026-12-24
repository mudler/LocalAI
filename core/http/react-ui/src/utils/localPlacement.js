// local_inference on a distributed frontend: where a model may run. The
// values are those of the server (core/config/local_inference.go).
export const PLACEMENT_WORKERS_ONLY = 'disabled'
export const PLACEMENT_AUTO = 'auto'

// The backend workers of the cluster and how many can take a load now. Agent
// workers run no model, so they do not count. A draining worker still serves
// the models it has, but takes no new one.
export function workerCounts(nodes) {
  const workers = (Array.isArray(nodes) ? nodes : []).filter(node => (node?.node_type || 'backend') === 'backend')
  return { total: workers.length, healthy: workers.filter(node => node.status === 'healthy').length }
}
