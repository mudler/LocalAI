// A single install that accepts workers (--accept-workers, on by default in
// auto) serves the cluster routes too, so GET /api/nodes answers with an empty
// list before any worker joins. That is one machine, not a cluster: it must
// keep the readings of the host. A distributed frontend is not a worker, so it
// stays a cluster whatever the list holds.
export function isPoolAlone(features, nodes) {
  return features?.distributed === false && features?.worker_pool === true
    && Array.isArray(nodes) && nodes.length === 0
}
