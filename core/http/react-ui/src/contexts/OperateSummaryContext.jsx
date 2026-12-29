import { createContext, useContext, useState, useCallback, useMemo } from 'react'
import { adminUsersApi, backendRunsApi, backendsApi, loadOutcomesApi, modelsApi, nodesApi, resourcesApi, systemApi, tracesApi, updateRunsApi } from '../utils/api'
import { useAuth } from '../context/AuthContext'
import { usePolling } from '../hooks/usePolling'
import { useOperations } from '../hooks/useOperations'
import { useUpdates } from './UpdatesContext'
import { useDistributedMode } from '../hooks/useDistributedMode'
import { thisMachineModels, thisMachineNode } from '../utils/thisMachineNode'
import { galleryUpdateMap } from '../utils/updates'
import { runsUnavailable } from '../utils/upgradeRun'
import { inRun, outsideRun, runJobs, runsNeedingYou } from '../utils/changes'
import { appendSample, capacityOf } from '../utils/operateStatus'
import { failedLoads } from '../utils/logModels'
import { crashesNeedingYou } from '../utils/backendRuns'

// The state of the installation, assembled once for everything in the Operate
// console: the rail's per-item signals and the overview's attention list.
//
// One poller, following OperationsContext — which exists because every
// consumer running its own setInterval against the same endpoint was the
// defect it was created to fix. Four endpoints doing that would be worse.
//
// The provider sits above the sidebar, which draws the Administration badges,
// so it is always mounted. `enabled` is true only while an administrator is on
// an Administration page: otherwise it asks nothing and no timer runs.
//
// Operations are NOT fetched here. OperationsContext already polls them for
// the sidebar badge and the operations strip, so this reads that instead of
// adding a second poll of /api/operations.
const OperateSummaryContext = createContext(null)

// Slower than the operations poll (1s) on purpose. Nothing here changes on a
// human timescale — a backend does not go stale mid-glance — and the values
// are ambient rather than awaited.
const POLL_INTERVAL_MS = 15_000

// A failed summary is not an event, so no toast: nobody asked for this data.
// Each source fails on its own, so one dead endpoint cannot blank the others,
// but its error is kept: an empty answer and no answer must not look alike.
async function settle(source, promise, fallback, errors) {
  try {
    return await promise
  } catch (err) {
    errors[source] = err?.message || String(err)
    return fallback
  }
}

// The sources of "Needs you". When one of them is unread, the list is not
// known to be complete.
const NEEDS_SOURCES = ['nodes', 'operations', 'updates', 'users', 'loads', 'crashes', 'runs']

// The newest runs, for what needs a person and for the recent changes.
const RUNS = 20
// A server that keeps no update runs has none to miss.
const readRuns = () => updateRunsApi.list(RUNS, { dismissed: true }).catch((err) => { if (runsUnavailable(err)) return { runs: [] }; throw err })

export function OperateSummaryProvider({ children, pollInterval = POLL_INTERVAL_MS, enabled = true }) {
  const [nodes, setNodes] = useState([])
  const [resources, setResources] = useState(null)
  const [resourcesLoaded, setResourcesLoaded] = useState(false)
  const [traces, setTraces] = useState(null)
  const [installed, setInstalled] = useState({ backends: null, models: null })
  const [running, setRunning] = useState(null)
  // The sign-ups that wait for an administrator, when sign-in is on.
  const [pendingUsers, setPendingUsers] = useState([])
  // The name of each person by id, for the changes a person made.
  const [userNames, setUserNames] = useState(() => new Map())
  // The newest update runs, dismissed ones too.
  const [runs, setRuns] = useState([])
  // The models each worker of a cluster has loaded; null until read.
  const [replicas, setReplicas] = useState(null)
  // The models whose last load failed, with how many workers run them.
  const [loads, setLoads] = useState([])
  // The models whose backend crashed and does not run again, or crashes again and again.
  const [crashes, setCrashes] = useState([])
  const { authEnabled, isAdmin } = useAuth()
  // The models this process holds in memory, for the Status page's capacity
  // row. Null until read, and on a cluster controller, whose models live on
  // the workers.
  const [loadedModels, setLoadedModels] = useState(null)
  // Readings of the memory pool taken while Operate is open, newest last. The
  // API keeps no history, so this is all the chart can honestly draw.
  const [samples, setSamples] = useState([])
  const [ready, setReady] = useState(false)
  // Why each source of the last poll could not be read; absent when it could.
  const [errors, setErrors] = useState({})
  const { operations, error: operationsError, loading: operationsLoading, refetch: refetchOperations } = useOperations()
  // The updates come from the shell-level provider (UpdatesContext), which
  // reads the cached read model once a minute for the whole app. This provider
  // used to poll /api/backends/upgrades itself every 15 s for the same fact.
  const updates = useUpdates()
  const updateRows = updates && updates.rows
  // The gallery backends that have a newer build, by name, with the nodes
  // that differ.
  const upgrades = useMemo(() => galleryUpdateMap(updateRows), [updateRows])
  // The cluster API answers 503 when distributed mode is off, so asking for it
  // on a single-node install is a guaranteed miss on every tick. The rail gates
  // the Nodes entry the same way.
  const { enabled: distributed, pool, shared, loading: distributedLoading, error: modeError, refetch: probeMode } = useDistributedMode({ enabled })
  const modeUnknown = Boolean(modeError)

  const fetchSummary = useCallback(async () => {
    // A page calls refresh when it mounts, before the cluster probe answers.
    // The mode is not known yet, and the poll below reads once it is.
    if (distributedLoading) return
    const failed = {}
    // An unknown mode is asked again each time, and the answer is used at once.
    // So is a worker pool, which changes kind when workers join or leave.
    let cluster = distributed
    let both = shared
    let unknown = false
    if (modeUnknown || pool || shared) {
      const answer = await probeMode()
      cluster = answer.cluster
      both = Boolean(answer.shared)
      unknown = Boolean(answer.error)
      if (unknown) failed.nodes = answer.error.message
    }
    const [n, r, tr, bi, mi, sys, us, outcomes, processes, ru, reps] = await Promise.all([
      cluster ? settle('nodes', nodesApi.list(), [], failed) : Promise.resolve([]),
      settle('resources', resourcesApi.get(), null, failed),
      settle('traces', tracesApi.summary(), null, failed),
      settle('installed', backendsApi.listInstalled?.() ?? Promise.resolve(null), null, failed),
      settle('models', modelsApi.listCapabilities(), null, failed),
      // Only this process's loader: on a distributed controller the models
      // live on workers, and the Nodes entry carries the cluster signal.
      (cluster && !both) || unknown ? Promise.resolve(null) : settle('system', systemApi.info(), null, failed),
      authEnabled && isAdmin ? settle('users', adminUsersApi.list(), null, failed) : Promise.resolve(null),
      settle('loads', loadOutcomesApi.list(), [], failed),
      settle('crashes', backendRunsApi.list(), null, failed),
      settle('runs', readRuns(), { runs: [] }, failed),
      cluster ? settle('replicas', nodesApi.allModels(), null, failed) : Promise.resolve(null),
    ])
    const replicaList = Array.isArray(reps) ? reps : null
    // A pool with workers runs models on this machine too.
    const machine = both && !failed.nodes ? thisMachineNode(r, sys) : null
    setReplicas(machine
      ? [...(replicaList || []), ...thisMachineModels(sys).map(m => ({ node_id: machine.id, model_name: m.model_name, state: 'loaded' }))]
      : replicaList)
    // The replicas also say on how many workers a failing model runs.
    setLoads(failedLoads(outcomes, replicaList || []))
    setCrashes(crashesNeedingYou(processes?.runs || [], outcomes))
    setRuns(Array.isArray(ru?.runs) ? ru.runs : [])
    const userList = Array.isArray(us) ? us : (us?.users || [])
    setPendingUsers(userList.filter(u => u.status === 'pending'))
    setUserNames(new Map(userList.map(u => [u.id, u.name || u.email])))
    const workers = Array.isArray(n) ? n : (n?.nodes || [])
    const nodeList = machine ? [machine, ...workers] : workers
    setNodes(nodeList)
    setResources(r)
    setResourcesLoaded(true)
    setTraces(tr)
    setInstalled({
      backends: Array.isArray(bi) ? bi.length : (bi?.backends?.length ?? null),
      models: mi?.data?.length ?? null,
    })
    // On a cluster the replicas say what runs, this machine's included.
    const loadedHere = !cluster && Array.isArray(sys?.loaded_models) ? sys.loaded_models : null
    setRunning(loadedHere ? loadedHere.length : null)
    setLoadedModels(loadedHere)
    // Without the workers, a cluster's reading would be the controller's own.
    if (!failed.nodes) setSamples(current => appendSample(current, capacityOf({ resources: r, nodes: nodeList, distributed: cluster }), Date.now()))
    setErrors(failed)
    setReady(true)
  }, [distributed, pool, shared, distributedLoading, modeUnknown, probeMode, authEnabled, isAdmin])

  // Wait for the cluster probe: several sources depend on the mode, and a
  // first tick taken before it answers would ask a cluster for local state.
  const { refetch } = usePolling(fetchSummary, pollInterval, { enabled: enabled && !distributedLoading })

  const updatesError = updates && (updates.backend?.error?.message || updates.models?.error?.message
    || (updates.addons?.on && updates.addons.status === 'error' ? updates.addons.error : null))
  const refreshUpdates = updates?.refresh
  const retry = useCallback(
    () => Promise.all([refetch(), refetchOperations?.(), refreshUpdates?.()]),
    [refetch, refetchOperations, refreshUpdates],
  )

  const value = useMemo(() => {
    // An update that waits for an answer. One that is only ready to start is
    // not a problem: "Happening now" says it in one line.
    const held = (updateRows || []).filter(row => row.state === 'held')
    // Only the newest run that nobody dismissed: an older one is history.
    const troubled = runsNeedingYou(runs)[0] || null
    // The failed job of an item is told by its run, also while the run goes on.
    const runOf = runJobs(troubled ? [troubled.run] : [])
    const failedOps = outsideRun(operations.filter(op => op.error && !inRun(op, runOf)), runs.find(r => r.state === 'running'))
    const unhealthyNodes = nodes.filter(n => nodeUnhealthy(n))

    // Only things a person would act on. An operation in flight is not a
    // problem, so a running install belongs in the rail's activity count and
    // not in here.
    const attention = [
      ...held.map(row => ({ id: `held:${row.id}`, kind: 'update-held', name: row.name, version: row.to })),
      ...(troubled ? [{
        id: `run:${troubled.run.id}`,
        kind: 'run-attention',
        runId: troubled.run.id,
        count: troubled.items.length,
        names: troubled.items.map(i => i.title || i.name),
        // Its failed jobs, dismissed with it.
        jobs: operations.filter(op => op.error && inRun(op, runOf)).map(op => op.jobID),
      }] : []),
      ...failedOps.map(op => ({
        id: `op:${op.id || op.uid || op.name}`,
        kind: 'operation-failed',
        name: op.name || op.id,
        detail: op.error,
      })),
      ...loads.map(load => ({ id: `load:${load.model}`, kind: 'load-failed', ...load })),
      ...crashes.map(crash => ({ id: `crash:${crash.model}`, kind: 'backend-crashed', ...crash })),
      ...(pendingUsers.length > 0 ? [{
        id: 'signups',
        kind: 'signups-waiting',
        count: pendingUsers.length,
        users: pendingUsers,
      }] : []),
      ...unhealthyNodes.map(n => ({
        id: `node:${n.id || n.name}`,
        kind: 'node-unhealthy',
        node: n.id || n.name,
        name: n.name || n.id,
        detail: n.status,
      })),
    ]

    const readErrors = {
      ...errors,
      ...(operationsError ? { operations: operationsError } : null),
      ...(updatesError ? { updates: updatesError } : null),
    }

    return {
      errors: readErrors,
      unread: NEEDS_SOURCES.filter(source => readErrors[source]),
      retry,
      upgrades,
      nodes,
      resources,
      resourcesLoading: !resourcesLoaded,
      resourcesUnavailable: resourcesLoaded && !resources,
      operations,
      traces,
      installed,
      loadedModels,
      samples,
      ready: ready && !operationsLoading,
      refresh: refetch,
      // null until the cluster probe answers, so a consumer can wait rather
      // than render the single-node view on a cluster for one frame.
      distributed: distributedLoading || modeUnknown ? null : distributed,
      attention,
      pendingUsers,
      userNames,
      runs,
      replicas,
      signals: {
        attention: attention.length || null,
        updates: updates && updates.badge && updates.badge.count ? updates.badge.count : null,
        updatesLevel: updates && updates.badge && updates.badge.failed ? 'error' : 'update',
        activity: operations.length || null,
        nodes: nodes.length ? `${nodes.length - unhealthyNodes.length}/${nodes.length}` : null,
        host: memoryPercent(resources),
        traces: traces?.errors || null,
        usage: traces?.total ? compact(traces.total) : null,
        running: running || null,
        pendingUsers: pendingUsers.length || null,
      },
    }
  }, [upgrades, updateRows, updates, nodes, resources, resourcesLoaded, operations, operationsError, operationsLoading, updatesError, errors, retry, traces, installed, running, loadedModels, samples, ready, refetch, distributed, distributedLoading, modeUnknown, pendingUsers, userNames, runs, replicas, loads, crashes])

  return (
    <OperateSummaryContext.Provider value={value}>
      {children}
    </OperateSummaryContext.Provider>
  )
}

// Node payloads have carried `healthy`, `status` and neither at different
// points. Treat an explicit negative as unhealthy and anything unrecognised as
// fine, so a shape change makes the panel quiet rather than crying wolf.
function nodeUnhealthy(node) {
  if (node?.healthy === false) return true
  if (typeof node?.status === 'string') {
    return ['unhealthy', 'down', 'offline', 'error'].includes(node.status.toLowerCase())
  }
  return false
}

// 18402 -> 18.4k. A rail signal has room for a shape, not a full figure.
function compact(n) {
  if (n < 1000) return String(n)
  if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`
  return `${(n / 1_000_000).toFixed(1)}M`
}

function memoryPercent(resources) {
  const ram = resources?.ram || resources?.aggregate?.ram
  const total = ram?.total ?? ram?.total_bytes
  const used = ram?.used ?? ram?.used_bytes
  if (!(total > 0) || !(used >= 0)) return null
  return `${Math.round((used / total) * 100)}%`
}

// Returns null outside the Operate console, where the provider is not mounted.
// Callers render nothing rather than guessing at a value.
export function useOperateSummary() {
  return useContext(OperateSummaryContext)
}
