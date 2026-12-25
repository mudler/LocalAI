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

// Whether the frontend may run a model itself. The server answers `disabled`
// for a frontend that never chose a value.
export function runsLocally(settings) {
  return settings?.local_inference === PLACEMENT_AUTO
}

// The models that this process runs itself, out of the rows of GET /system
// (utils/localHost.js). On a distributed frontend that list also holds the
// models of the workers; only a model with a process of this host has a pid.
export function ownModels(rows) {
  return (Array.isArray(rows) ? rows : []).filter(row => row?.pid != null)
}
