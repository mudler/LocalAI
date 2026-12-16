// Where the page of a worker lives.
export const workerPath = (id, tab) => `/app/nodes/${encodeURIComponent(id)}${tab ? `?tab=${tab}` : ''}`
export const splitPath = id => `/app/nodes/split/${encodeURIComponent(id)}`
