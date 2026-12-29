import { useState, useEffect, useCallback, useRef } from 'react'
import { nodesApi } from '../utils/api'
import { apiUrl } from '../utils/basePath'
import { isPoolAlone } from '../utils/poolAlone'

// useDistributedMode probes /api/nodes to decide whether the running LocalAI
// is in distributed mode. Only the server saying so makes it standalone: 503
// naming distributed mode, or no such route. Any other failure (the registry
// database, a proxy, the network) says nothing about the mode, so a cluster
// must not turn into a single node because of it.
//
// Returns:
//   enabled  — true when the cluster API answered OK and has not since said
//              that distributed mode is off. False for a worker pool with no
//              worker (see utils/poolAlone.js)
//   pool     — true for such a pool: a worker can join it at any time, so a
//              caller that polls should call refetch again
//   shared   — true for a pool with workers: this machine runs models beside
//              them, so totals count it
//   nodes    — the most recent /api/nodes response (array; possibly empty)
//   loading  — true until the first probe completes
//   error    — why the mode is still unknown, or null once it is known
//   refetch  — manual trigger; the picker calls this after install/delete.
//              Resolves to { cluster, error } of this probe, for a caller that
//              cannot wait for the next render
//
// Components that need a live nodes list (e.g. install picker) re-call
// refetch after operations complete. The hook does not poll on its own —
// the Nodes page handles its own 5s polling and the Backends gallery only
// needs a one-shot read on mount.
const saysStandalone = (err) => err?.status === 404 || (err?.status === 503 && /distributed/i.test(err.message))

// An unreadable answer leaves the list to speak for itself.
const readFeatures = () => fetch(apiUrl('/api/features'))
  .then(r => (r.ok ? r.json() : null))
  .catch(() => null)

export function useDistributedMode({ enabled: active = true } = {}) {
  // null until the server has said which it is
  const [mode, setMode] = useState(null)
  const [nodes, setNodes] = useState([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(null)
  const [shared, setShared] = useState(false)
  const featuresRef = useRef(null)

  const probe = useCallback(async () => {
    try {
      const data = await nodesApi.list()
      const list = Array.isArray(data) ? data : []
      // A server does not change its kind, so one good answer is enough.
      const features = featuresRef.current ?? (featuresRef.current = await readFeatures())
      const alone = isPoolAlone(features, list)
      const both = !alone && features?.distributed === false && features?.worker_pool === true
      setShared(both)
      setNodes(list)
      setMode(alone ? 'pool' : 'cluster')
      setError(null)
      return { cluster: !alone, shared: both, error: null }
    } catch (err) {
      if (saysStandalone(err)) {
        setNodes([])
        setMode('single')
        setError(null)
        return { cluster: false, error: null }
      }
      setError(err)
      return { cluster: false, error: err }
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { if (active) probe() }, [probe, active])

  return { enabled: mode === 'cluster', pool: mode === 'pool', shared: mode === 'cluster' && shared, nodes, loading, error: mode === null ? error : null, refetch: probe }
}
