import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { backendLogsApi, backendRunsApi, loadOutcomesApi, nodesApi, systemApi } from '../utils/api'
import { buildLogModels, isOffline } from '../utils/logModels'
import { useDistributedMode } from './useDistributedMode'
import { usePolling } from './usePolling'

const POLL_MS = 5_000
// Asking each worker which logs it holds is one call per worker, so it is done
// far less often than the rest.
const LOGS_EVERY_MS = 60_000

const list = value => (Array.isArray(value) ? value : [])

// The models that have a log or a load outcome, on this server and on the
// workers, polled while a log view is open.
//
//   model    the ID of the model to pick out of the list, as `model`
//
// Returns { models, model, cluster, nodes, storage, ready, error, refresh }. `storage`
// says whether the logs of this server survive a restart, or null. A source
// that fails keeps its last answer; `error` is set only when there never was one.
export function useLogModels({ model: wanted } = {}) {
  const { enabled: cluster, loading: probing } = useDistributedMode()
  const [data, setData] = useState(null)
  const [error, setError] = useState(null)
  const last = useRef({ nodes: [], nodeModels: [], nodeLogs: {}, localLogs: [], localLoaded: [], outcomes: [], runs: null })
  const logsReadAt = useRef(0)

  const read = useCallback(async () => {
    const failures = []
    const keep = async (key, promise) => {
      try {
        const value = await promise
        last.current = { ...last.current, [key]: value }
      } catch (err) {
        failures.push(err)
      }
    }
    await Promise.all([
      keep('outcomes', loadOutcomesApi.list()),
      keep('runs', backendRunsApi.list()),
      keep('localLogs', backendLogsApi.listModels().then(list)),
      // A frontend of a cluster can run a model itself, but this list also names
      // the models of the workers. Only a model with a process runs here.
      keep('localLoaded', systemApi.info().then(info => list(info?.loaded_models).filter(m => !cluster || m.process))),
      ...(cluster ? [
        keep('nodes', nodesApi.list().then(list)),
        keep('nodeModels', nodesApi.allModels().then(list)),
      ] : []),
    ])
    if (cluster && Date.now() - logsReadAt.current > LOGS_EVERY_MS) {
      logsReadAt.current = Date.now()
      const online = last.current.nodes.filter(n => (!n.node_type || n.node_type === 'backend') && !isOffline(n))
      // One worker that does not answer must not hide the others, or hold them up.
      const held = await Promise.all(online.map(n => nodesApi.getBackendLogs(n.id).then(ids => [n.id, list(ids)], () => [n.id, last.current.nodeLogs[n.id] || []])))
      last.current = { ...last.current, nodeLogs: Object.fromEntries(held) }
    }
    const everything = failures.length === (cluster ? 6 : 4)
    setError(everything ? failures[0] : null)
    setData(current => (everything ? current : last.current))
  }, [cluster])

  const { refetch } = usePolling(read, POLL_MS, { enabled: !probing })
  const refresh = useCallback(() => { logsReadAt.current = 0; return refetch() }, [refetch])

  // Another model may be new since the workers were last asked.
  useEffect(() => { logsReadAt.current = 0 }, [wanted])

  const models = useMemo(() => (data ? buildLogModels(data) : []), [data])
  const model = useMemo(() => models.find(m => m.id === wanted) || null, [models, wanted])
  return { models, model, cluster, nodes: data?.nodes || [], storage: data?.runs?.storage || null, ready: data !== null, error, refresh }
}
