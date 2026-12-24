// The address of each entity's own page. Every view builds its links here, so
// an entity has one address and a route change is one edit.
const enc = encodeURIComponent

export const modelPath = id => `/app/models/${enc(id)}`
export const modelEditorPath = name => `/app/model-editor/${enc(name)}`
export const modelLogsPath = name => `/app/backend-logs/${enc(name)}`

export const workerPath = (id, tab) => `/app/nodes/${enc(id)}${tab ? `?tab=${tab}` : ''}`
export const splitPath = id => `/app/nodes/split/${enc(id)}`
// The log of one replica: the process of one model on one worker.
export const replicaLogsPath = (nodeId, model, replica = 0) => `/app/node-backend-logs/${enc(nodeId)}/${enc(`${model}#${replica ?? 0}`)}`

// Opens the rule of a model in the Placement sheet, or a new rule for a model
// that has none.
export const rulePath = model => `/app/scheduling?rule=${enc(model)}`
