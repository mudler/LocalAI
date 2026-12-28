import { hostAsNode } from '../../utils/localHost.js'
import { ownModels } from '../../utils/localPlacement.js'
import { memoryOf } from '../../utils/swarm.js'

// What the first row of the Workers roster says about the frontend itself,
// worked out from the readings the This machine page already uses: GET
// /api/resources (host capacity) and GET /system (loaded models, as rows of
// utils/localHost.js).
//
// The frontend is not a node of the registry, so the row has no id, no state
// to change and no action. `percent` is its use in whole percent. `memory` is the GPU memory when the host reports any
// and system memory otherwise; it is null while no reading exists.
export function thisMachineRow({ resources, rows } = {}) {
  const memory = memoryOf(hostAsNode(resources) || {})
  const models = ownModels(rows)
  return {
    memory,
    percent: memory ? Math.round(memory.usagePercent) : null,
    modelCount: models.length,
    modelNames: models.map(model => model.model_name),
    actions: [],
  }
}
