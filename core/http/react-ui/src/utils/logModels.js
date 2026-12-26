// Which models have a log or a load outcome, and where. The Logs page lists
// them, and the viewer shows one of them. Pure: the hook useLogModels reads the
// server and passes the answers here.
//
// A state is only what the server said:
//   failed    the last load ended with an error and no copy runs there
//   loaded    a copy runs
//   stopped   it loaded since the server started and does not run now
//   idle      it does not run, and the server has no record of a load

export const LOCAL = '' // the key of this server among the workers

const OFFLINE = new Set(['unhealthy', 'offline', 'down', 'error'])
const RANK = { failed: 0, loaded: 1, stopped: 2, idle: 3 }

export const isOffline = node => node?.healthy === false || OFFLINE.has(String(node?.status || '').toLowerCase())

function stateOf({ loaded, outcome }) {
  if (loaded) return 'loaded'
  if (outcome?.status === 'failed') return 'failed'
  return outcome ? 'stopped' : 'idle'
}

//   nodes        the workers; [] on a single server
//   nodeModels   the replicas that run on the workers
//   nodeLogs     { [nodeId]: [model id] } the models a worker has output of
//   localLogs    the models this server has output of
//   localLoaded  [{ id, backend }] the models this server itself runs
//   outcomes     how the last loads ended
export function buildLogModels({ nodes = [], nodeModels = [], nodeLogs = {}, localLogs = [], localLoaded = [], outcomes = [] }) {
  const models = new Map()
  const names = new Map(nodes.map(n => [n.id, n]))
  const copy = (model, nodeId, nodeName) => {
    if (!models.has(model)) models.set(model, new Map())
    const copies = models.get(model)
    if (!copies.has(nodeId)) {
      const node = names.get(nodeId)
      copies.set(nodeId, { nodeId, name: node?.name || nodeName || nodeId, offline: isOffline(node), replicas: [], hasLog: false, loaded: false, backend: '', outcome: null })
    }
    return copies.get(nodeId)
  }
  for (const id of localLogs) copy(id, LOCAL).hasLog = true
  for (const m of localLoaded) Object.assign(copy(m.id, LOCAL), { loaded: true, backend: m.backend || '' })
  for (const [nodeId, ids] of Object.entries(nodeLogs)) for (const id of ids || []) copy(id, nodeId).hasLog = true
  for (const m of nodeModels) {
    const c = copy(m.model_name, m.node_id)
    c.replicas.push(m.replica_index ?? 0)
    c.loaded = true
    c.backend ||= m.backend_type || ''
  }
  for (const o of outcomes) {
    const c = copy(o.model, o.node_id || LOCAL, o.node_name)
    c.outcome = o
    c.backend ||= o.backend || ''
  }
  return [...models].map(([id, copies]) => {
    const list = [...copies.values()]
    for (const c of list) {
      c.state = stateOf(c)
      c.replicas.sort((a, b) => a - b)
    }
    list.sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
    const count = state => list.filter(c => c.state === state).length
    const failed = count('failed')
    const loaded = count('loaded')
    return {
      id,
      copies: list,
      failed,
      loaded,
      // Where the model runs or was meant to run. An old log does not count.
      wanted: failed + loaded,
      state: list.map(c => c.state).sort((a, b) => RANK[a] - RANK[b])[0],
      backend: list.find(c => c.backend)?.backend || '',
      endedAt: list.map(c => c.outcome?.ended_at || '').sort().at(-1) || '',
    }
  }).sort((a, b) => a.id.localeCompare(b.id, undefined, { numeric: true }))
}

// The models that need a person because a load failed and nobody put it aside:
//   [{ model, outcomes, wanted }]
// `outcomes` are the failures, the newest first. `wanted` is the number of
// workers that run the model or failed to.
export function failedLoads(outcomes, nodeModels = []) {
  const models = new Map()
  for (const o of outcomes) {
    if (o.status !== 'failed' || o.dismissed) continue
    if (!models.has(o.model)) models.set(o.model, [])
    models.get(o.model).push(o)
  }
  return [...models].map(([model, list]) => ({
    model,
    outcomes: list,
    wanted: new Set([...list.map(o => o.node_id || LOCAL), ...nodeModels.filter(m => m.model_name === model).map(m => m.node_id)]).size,
  }))
}

// The groups of the picker. A model that runs somewhere stays under Loaded when
// one worker failed: it did start. It comes first there.
export function groupLogModels(models, find = '') {
  const q = find.trim().toLowerCase()
  const list = q ? models.filter(m => m.id.toLowerCase().includes(q)) : models
  const runs = m => m.loaded > 0
  return [
    { id: 'failed', models: list.filter(m => m.state === 'failed' && !runs(m)).sort((a, b) => b.endedAt.localeCompare(a.endedAt)) },
    { id: 'loaded', models: list.filter(runs).sort((a, b) => (b.failed > 0) - (a.failed > 0)) },
    { id: 'stopped', models: list.filter(m => m.state === 'stopped' || m.state === 'idle') },
  ].filter(g => g.models.length > 0)
}

// Each shown worker is one live stream, and a browser and a frontend can hold
// only so many.
export const MAX_STREAMS = 6

// The workers the viewer shows. `picked` are the ids in the address; none
// means All. All shows each worker up to the limit. Over the limit it shows the
// ones that failed, or the first one when none did.
export function shownCopies(copies, picked = []) {
  if (copies.length <= 1) return copies
  const chosen = copies.filter(c => picked.includes(c.nodeId)).slice(0, MAX_STREAMS)
  if (chosen.length > 0) return chosen
  if (copies.length <= MAX_STREAMS) return copies
  const failed = copies.filter(c => c.state === 'failed').slice(0, MAX_STREAMS)
  return failed.length > 0 ? failed : copies.slice(0, 1)
}

// The address after a press on a worker. Up to the limit the workers are a
// choice of one; over it they add up, because All cannot show them all.
export function pickCopy(copies, shown, nodeId) {
  if (copies.length <= MAX_STREAMS) return [nodeId]
  const ids = shown.map(c => c.nodeId)
  if (ids.includes(nodeId)) return ids.length > 1 ? ids.filter(id => id !== nodeId) : ids
  return ids.length < MAX_STREAMS ? [...ids, nodeId] : ids
}
