import { hostAsNode, localModelRows } from './localHost.js'
import { ownModels } from './localPlacement.js'

// The machine of a worker pool as one more node, for the totals: it runs
// models too, but it is not in the registry. A distributed frontend is not a
// worker and is never added.
//
// A worker on this same host is counted as a machine of its own: a worker
// reports nothing that says where it runs, so the two cannot be told apart.
export function thisMachineModels(system) {
  return ownModels(localModelRows(system))
}

export function thisMachineNode(resources, system) {
  const node = hostAsNode(resources)
  if (!node) return null
  return {
    ...node,
    local: true,
    node_type: 'backend',
    model_count: thisMachineModels(system).length,
    in_flight_count: resources.telemetry?.live?.in_flight || 0,
    ...(resources.telemetry ? { telemetry: resources.telemetry } : {}),
  }
}
