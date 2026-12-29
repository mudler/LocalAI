/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { nodesApi, settingsApi } from '../utils/api'
import { DRAINABLE_STATUSES, paginateNodes, runBounded, sortNodes } from '../utils/nodeFleet'
import { attentionOf, isDown, memoryOf, updateTargets } from '../utils/swarm'
import { chipCounts, isSplit, matchesChip, matchesQuery, rosterSummary, splitAsRow } from '../utils/workerRoster'
import { useNodeList, usePhone, useReplicas } from '../hooks/useSwarm'
import { useFleetHistory, useReadingClock } from '../hooks/useTelemetryHistory'
import { fleetTelemetry } from '../utils/nodeTelemetry'
import { brokenConnections } from '../utils/workerStatus'
import { useClusterSettings } from '../hooks/useClusterSettings'
import { useSplitManagement } from '../hooks/useSplitManagement'
import { useOperateSummary } from '../contexts/OperateSummaryContext'
import { clusterEviction, evictionCounts } from '../components/nodes/nodeEviction'
import { useUpdates } from '../contexts/UpdatesContext'
import NodeUpdateDialog from '../components/updates/NodeUpdateDialog'
import { Button, Callout, EmptyState, Segmented, PageLoading } from '../components/ui'
import ConfirmDialog from '../components/ConfirmDialog'
import ActionMenu from '../components/ActionMenu'
import AdminPage from '../components/admin/AdminPage'
import AdminFilterBar from '../components/admin/AdminFilterBar'
import LocalMachineView from '../components/nodes/LocalMachineView'
import ClusterSheet from '../components/cluster/ClusterSheet'
import ConnectivityPill from '../components/swarm/ConnectivityPill'
import FleetStrip from '../components/swarm/FleetStrip'
import NodeMap from '../components/swarm/NodeMap'
import RunningModels from '../components/swarm/RunningModels'
import DaysHistory from '../components/swarm/DaysHistory'
import WorkerRoster from '../components/swarm/WorkerRoster'
import SplitWorkers from '../components/swarm/SplitWorkers'
import { runsLocally } from '../utils/localPlacement'
import CapacityChart from '../components/operate/CapacityChart'
import { capacityOf } from '../utils/operateStatus'
import { isPoolAlone } from '../utils/poolAlone'
import { thisMachineModels, thisMachineNode } from '../utils/thisMachineNode'
import { useLocalMachine } from '../hooks/useLocalMachine'
import LocalOperatorRefusal from '../components/swarm/LocalOperatorRefusal'
import { localOperatorRefusal } from '../utils/addWorker'
import { SplitCallout, SplitDialogs } from '../components/swarm/SplitParts'
import Icon from '../components/Icon'
import './swarm.css'
import './workers.css'
import './operate.css'

const CHIPS = ['all', 'healthy', 'attention', 'offline', 'pending']
const SORTS = [['name', 'table.node'], ['status', 'table.state'], ['_memory', 'table.memory'], ['model_count', 'table.models'], ['_seen', 'table.lastSeen'], ['version', 'table.version']]
const ATTENTION_FILTERS = ['pending', 'down', 'connection', 'lowVram', 'lowRam', 'lowDisk']
const TYPES = ['backend', 'agent', 'model-split']

// The workers of the cluster as one roster: every machine, whatever way it
// connects, each row a link to the page of that worker. A header with the
// connectivity of the frontends, the cluster settings (a side sheet) and Add
// worker. The roster is also drawn as a map of the workers, or as the models
// running across them. A single install never reaches the cluster view: it
// shows the machine instead, with the way to add more. That includes a worker
// pool with no worker yet. A pool with workers runs models on this machine
// too: it is the first row of its roster, which opens the same view
// (?view=machine). A distributed frontend is not a worker and has no row; a
// link leads to its own readings, at the same address.
export default function Nodes() {
  const { addToast, features } = useOutletContext()
  // A worker pool (--accept-workers) has no cluster settings to edit, and its
  // Add worker flow needs no distributed mode.
  const pool = features?.worker_pool === true
  const distributed = features?.distributed === true
  const { t } = useTranslation('swarm')
  const { t: tc } = useTranslation('cluster')
  const summary = useOperateSummary()
  const { nodes, aggregates, status: loadStatus, refetch } = useNodeList()
  const replicas = useReplicas()
  const cluster = useClusterSettings({ enabled: loadStatus === 'ready' && !pool })
  const m = useSplitManagement({ addToast, nodes: loadStatus === 'ready' ? nodes : undefined, enabled: loadStatus === 'ready' })
  const phone = usePhone()

  // The view is in the address, so Back from a model's page returns to it.
  const [params, setParams] = useSearchParams()
  const view = ['map', 'models', 'history'].includes(params.get('view')) ? params.get('view') : 'list'
  const setView = useCallback(next => setParams(current => {
    const query = new URLSearchParams(current)
    if (next === 'list') query.delete('view')
    else query.set('view', next)
    return query
  }, { replace: true }), [setParams])
  const [query, setQuery] = useState('')
  const [chip, setChip] = useState('all')
  const [type, setType] = useState('')
  const [groupBy, setGroupBy] = useState('none')
  const [reason, setReason] = useState('')
  const [sort, setSort] = useState({ key: 'name', direction: 'asc' })
  const [page, setPage] = useState(1)
  const [selectedIds, setSelectedIds] = useState(() => new Set())
  const [confirmRemove, setConfirmRemove] = useState(false)
  const [bulkRunning, setBulkRunning] = useState(false)
  const bulkRef = useRef(false)
  const [busyId, setBusyId] = useState(null)
  const [clusterOpen, setClusterOpen] = useState(false)
  // The Settings switch that nodes follow, read once and again after a change
  // of the nodes (it is not part of the node list).
  const [clusterSettings, setClusterSettings] = useState(null)
  useEffect(() => {
    if (loadStatus !== 'ready') return undefined
    let live = true
    settingsApi.get().then(data => { if (live) setClusterSettings(data) }).catch(() => {})
    return () => { live = false }
  }, [loadStatus])

  // Phones do not draw the map: a tangle of lines is no use at 390 px.
  const shownView = phone && view === 'map' ? 'list' : view

  const loadReplicas = replicas.load
  // The roster names the models each node runs, so it reads the replicas too,
  // and again when a node says that its number of models changed.
  useEffect(() => { void loadReplicas() }, [loadReplicas])
  const loadedCounts = loadStatus === 'ready' ? nodes.map(node => `${node.id}:${node.model_count || 0}`).sort().join(' ') : null
  const readCounts = useRef(null)
  useEffect(() => {
    if (loadedCounts === null) return
    if (readCounts.current !== null && readCounts.current !== loadedCounts) void loadReplicas(true)
    readCounts.current = loadedCounts
  }, [loadedCounts, loadReplicas])

  // A selection never outlives its node.
  useEffect(() => {
    if (loadStatus !== 'ready') return
    setSelectedIds(current => {
      const live = new Set(nodes.map(node => node.id))
      const kept = [...current].filter(id => live.has(id))
      return kept.length === current.size ? current : new Set(kept)
    })
  }, [nodes, loadStatus])

  // What needs a look: the reasons of the cluster, and a connection that fails.
  const reasons = useMemo(() => {
    const map = attentionOf(nodes)
    for (const node of nodes) {
      if (!isDown(node) && node.status !== 'pending' && brokenConnections(node).length > 0) map.set(node.id, [...(map.get(node.id) || []), 'connection'])
    }
    return map
  }, [nodes])
  const nodeNames = useMemo(() => new Map(nodes.map(node => [node.id, node.name])), [nodes])
  // Every machine of the cluster: the nodes and the model-split workers.
  const allRows = useMemo(() => [...nodes, ...m.split.workers.map(worker => splitAsRow(worker, nodeNames))], [nodes, m.split.workers, nodeNames])
  const modelsByNode = useMemo(() => {
    if (replicas.state !== 'loaded') return null
    const map = new Map()
    for (const row of replicas.rows) {
      if (row.state && row.state !== 'loaded') continue
      map.set(row.node_id, [...new Set([...(map.get(row.node_id) || []), row.model_name])])
    }
    return map
  }, [replicas.rows, replicas.state])
  // A pool runs models on this machine too, so the totals count it.
  const local = useLocalMachine({ enabled: pool })
  const machine = useMemo(() => (pool ? thisMachineNode(local.resources, local.system) : null), [pool, local.resources, local.system])
  const counted = useMemo(() => (machine ? [machine, ...allRows] : allRows), [machine, allRows])
  const countedModels = useMemo(() => (machine && modelsByNode
    ? new Map(modelsByNode).set(machine.id, thisMachineModels(local.system).map(m => m.model_name))
    : modelsByNode), [machine, modelsByNode, local.system])
  const strip = useMemo(() => rosterSummary(counted, reasons, countedModels), [counted, reasons, countedModels])
  // The readings of now for the totals of the strip, and the last hour of every
  // worker in one request for the graphs.
  const now = useReadingClock(nodes.some(node => node.telemetry?.live))
  const fleet = fleetTelemetry(machine ? [machine, ...nodes] : nodes, aggregates, { isDown, now })
  const batch = useFleetHistory({ enabled: loadStatus === 'ready' })
  const runningCount = useMemo(() => {
    if (replicas.state !== 'loaded') return nodes.reduce((sum, node) => sum + (node.model_count || 0), 0)
    return new Set(replicas.rows.filter(row => !row.state || row.state === 'loaded').map(row => row.model_name)).size
  }, [nodes, replicas.rows, replicas.state])
  const labelKeys = useMemo(() => [...new Set(nodes.flatMap(node => Object.keys(node.labels || {})))].sort(), [nodes])
  const reasonCounts = useMemo(() => Object.fromEntries(ATTENTION_FILTERS.map(key => [key, [...reasons.values()].filter(list => list.includes(key)).length])), [reasons])
  const counts = useMemo(() => chipCounts(counted, reasons), [counted, reasons])

  const matches = useCallback((row, models) => (
    matchesChip(row, chip, reasons)
    && matchesQuery(row, query, models)
    && (!type || (row.node_type || 'backend') === type)
    && (!reason || reasons.get(row.id)?.includes(reason))
  ), [chip, query, type, reason, reasons])
  const filtered = useMemo(() => allRows.filter(row => matches(row, modelsByNode?.get(row.id))), [allRows, matches, modelsByNode])
  const machineName = t('localMachine.name')
  const localRow = machine ? { ...machine, name: machineName } : null
  const shownLocal = localRow && matches(localRow, countedModels?.get(localRow.id)) ? localRow : null
  const ordered = useMemo(() => {
    const keyed = filtered.map(row => ({ ...row, _memory: isSplit(row) ? row.total_ram : memoryOf(row)?.total ?? null, _seen: Date.parse(row.last_heartbeat) || null }))
    return sortNodes(keyed, sort)
  }, [filtered, sort])
  const pagination = useMemo(() => paginateNodes(ordered, page), [ordered, page])

  useEffect(() => { if (pagination.page !== page) setPage(pagination.page) }, [page, pagination.page])
  useEffect(() => { setPage(1) }, [query, chip, type, reason, groupBy])

  // The server refuses an approval that is not from its own machine when
  // authentication is off. Its message and the command for the host show on the
  // page, where a toast would be gone before the command is read.
  const [refusal, setRefusal] = useState(null)
  const approve = async id => {
    setBusyId(id)
    setRefusal(null)
    try {
      await nodesApi.approve(id)
      addToast(t('toast.approvedOne'), 'success')
      await refetch()
    } catch (error) {
      const refused = localOperatorRefusal(error, id)
      if (refused) setRefusal({ ...refused, id })
      else addToast(error.message, 'error')
    } finally {
      setBusyId(null)
    }
  }

  const runBulk = action => {
    if (bulkRef.current) return
    bulkRef.current = true
    setBulkRunning(true)
    const ids = [...selectedIds]
    const need = action === 'drain' ? DRAINABLE_STATUSES : action === 'resume' ? ['draining'] : null
    const status = new Map(nodes.map(node => [node.id, node.status]))
    const eligible = need ? ids.filter(id => need.includes(status.get(id))) : ids
    const skipped = ids.length - eligible.length
    void (async () => {
      try {
        const results = await runBounded(eligible, 8, id => nodesApi[action](id))
        const succeeded = results.filter(result => result.status === 'fulfilled').length
        const failed = results.length - succeeded
        const label = t(`bulk.done.${action}`)
        addToast(t('bulk.result', { label, succeeded, failed, skipped }), failed || skipped ? 'warning' : 'success')
        await refetch()
      } finally {
        setConfirmRemove(false)
        bulkRef.current = false
        setBulkRunning(false)
      }
    })()
  }

  // Every update asks first: a worker stops the running models of a backend
  // before it installs the new one. The dialog names them, then runs the
  // nodes one after another and shows each result.
  const updates = useUpdates()
  const targets = useMemo(
    () => updateTargets({ rows: updates?.rows, items: updates?.snapshot?.items, nodes, selectedIds }),
    [updates?.rows, updates?.snapshot, nodes, selectedIds],
  )
  const [updatePlan, setUpdatePlan] = useState(null)
  const updateBackends = () => { if (targets.entries.length > 0) setUpdatePlan(targets.entries) }

  const cta = (
    <>
      {!pool && <Button icon="settings" onClick={() => setClusterOpen(true)} data-testid="cluster-settings-open">{tc('sheet.title')}</Button>}
      <Button variant="primary" icon="plus" to="/app/nodes/add" data-testid="add-worker">{tc('page.add')}</Button>
      <Button icon="share" to="/app/nodes/join" data-testid="join-instance">{tc('page.join')}</Button>
      {m.split.distributed && (
        <ActionMenu
          buttonIconOnly buttonIcon="more-vertical" align="end" buttonTestId="workers-more"
          triggerLabel={tc('page.more')} ariaLabel={tc('page.more')}
          items={[{ key: 'split-server', icon: 'settings', label: t('splitServer.open'), onClick: m.openSetup, testId: 'workers-split-setup' }]}
        />
      )}
    </>
  )
  const clusterSheet = clusterOpen && !pool ? <ClusterSheet onClose={() => setClusterOpen(false)} /> : null

  if (loadStatus === 'loading') return <div className="page sw-page"><PageLoading /></div>
  // /api/features says whether an empty list is a pool or a cluster.
  if (loadStatus === 'ready' && nodes.length === 0 && !features) return <div className="page sw-page"><PageLoading /></div>
  const alone = loadStatus === 'ready' && isPoolAlone(features, nodes)
  const machineAsked = (pool || distributed) && params.get('view') === 'machine'
  if (loadStatus === 'single' || alone || machineAsked) {
    const back = machineAsked && !alone && loadStatus !== 'single'
    return (
      <LocalMachineView
        addToast={addToast} poolReason={features?.worker_pool_reason} extra={<SplitWorkers addToast={addToast} />}
        addWorker={alone} back={back} controller={back && distributed}
        rule={back && pool && runsLocally(clusterSettings)}
      />
    )
  }
  const controllerLink = distributed && (
    <p className="wk-controller">
      <Link className="dk-link" to="/app/nodes?view=machine" data-testid="controller-open">{tc('controller.link')}</Link>
      <span>{tc('controller.sub')}</span>
    </p>
  )
  // What the cluster holds now, and since Administration was opened.
  const capacity = capacityOf({ resources: summary?.resources, nodes: summary?.nodes, distributed: true })
  if (loadStatus === 'ready' && allRows.length === 0) {
    return (
      <AdminPage
        title={t('nodes.title')} action={cta} sheet={clusterSheet} data-testid="swarm-first-run"
        supporting={<ConnectivitySupporting text={tc('page.supportingEmpty')} settings={cluster.data} />}
      >
        {controllerLink}
        <EmptyState
          title={t('first.title')} body={pool ? t('first.poolSub') : t('first.sub')} icon="nodes"
          actions={<Button variant="primary" icon="plus" to="/app/nodes/add">{tc('page.add')}</Button>}
        />
      </AdminPage>
    )
  }

  const evictionCluster = clusterEviction(clusterSettings, nodes)
  const evictionTotals = evictionCounts(nodes)

  const updateLabel = targets.backends.length === 1
    ? t('update.named', { backend: targets.backends[0], count: targets.nodeIds.length })
    : t('update.many', { count: targets.nodeIds.length })
  const filterCount = [type, groupBy !== 'none', reason].filter(Boolean).length
  const select = (label, value, onChange, children) => (
    <label className="wk-filter">
      <span>{label}</span>
      <span className="dk-select-wrap"><select className="dk-select" value={value} onChange={event => onChange(event.target.value)}>{children}</select></span>
    </label>
  )

  return (
    <AdminPage
      title={t('nodes.title')}
      className="wk-page"
      data-testid="swarm-nodes"
      action={cta}
      sheet={clusterSheet}
      supporting={<ConnectivitySupporting text={tc('page.supporting', { online: strip.online, total: strip.total })} settings={cluster.data} />}
      summary={<FleetStrip pool={pool} summary={strip} telemetry={fleet} batch={batch} now={now} />}
    >
      {loadStatus === 'error' && (
        <Callout tone="error" role="alert" title={t('nodes.stale')} actions={<Button size="sm" icon="refresh" onClick={refetch}>{t('nodes.retry')}</Button>} />
      )}
      <SplitCallout m={m} />

      {/* The view switch has a row of its own, so it stays in place when a view
          has no list to search, filter or sort. */}
      <div className="wk-viewbar" data-testid="view-bar">
        <Segmented
          mode="radio" label={t('nodes.view')} value={shownView} onChange={setView}
          options={[
            { id: 'list', label: t('nodes.list') },
            ...(phone ? [] : [{ id: 'map', label: t('nodes.map') }]),
            { id: 'models', label: t('nodes.running'), count: runningCount },
            { id: 'history', label: tc('history.tab') },
          ]}
        />
        {targets.entries.length > 0 && <Button size="sm" icon="arrow-up" onClick={updateBackends} data-testid="bulk-update">{updateLabel}</Button>}
      </div>

      {shownView !== 'history' && (
        <AdminFilterBar
          search={{ value: query, onChange: setQuery, label: tc('page.search'), placeholder: tc('page.searchPlaceholder') }}
          chips={{
            label: t('nodes.filter'), value: chip, onChange: setChip,
            options: CHIPS.map(id => ({ id, label: tc(`page.chip.${id}`), count: counts[id] })),
          }}
          filters={{
            count: filterCount,
            children: (
              <>
                {select(t('nodes.filterType'), type, setType, (
                  <>
                    <option value="">{t('nodes.anyType')}</option>
                    {TYPES.map(value => <option key={value} value={value}>{tc(`page.type.${value}`)}</option>)}
                  </>
                ))}
                {select(t('nodes.group'), groupBy, setGroupBy, (
                  <>
                    <option value="none">{t('nodes.noGroup')}</option>
                    <option value="node_type">{t('nodes.groupType')}</option>
                    {labelKeys.map(key => <option key={key} value={`label:${key}`}>{t('nodes.groupLabel', { key })}</option>)}
                  </>
                ))}
                {select(tc('page.reason'), reason, setReason, (
                  <>
                    <option value="">{tc('page.anyReason')}</option>
                    {ATTENTION_FILTERS.filter(key => reasonCounts[key] > 0 || reason === key).map(key => <option key={key} value={key}>{t(`attention.${key}Filter`)} ({reasonCounts[key]})</option>)}
                  </>
                ))}
              </>
            ),
          }}
          sort={{
            value: sort.key, onChange: key => setSort({ key, direction: 'asc' }),
            options: SORTS.map(([key, label]) => ({ id: key, label: t(label) })),
          }}
          extra={(
            <Button
              size="sm" icon="arrow-up" aria-label={t('nodes.sortDirection')} aria-pressed={sort.direction === 'desc'}
              className="wk-sortdir" data-dir={sort.direction}
              onClick={() => setSort(current => ({ ...current, direction: current.direction === 'asc' ? 'desc' : 'asc' }))}
            />
          )}
        />
      )}

      {shownView === 'list' && (
        <>
          {selectedIds.size > 0 && (
            <div className="sw-selection" role="group" aria-label={t('bulk.label')}>
              <strong aria-live="polite">{t('bulk.selected', { count: selectedIds.size })}</strong>
              <Button size="sm" disabled={bulkRunning} onClick={() => runBulk('drain')}>{t('bulk.drain')}</Button>
              <Button size="sm" disabled={bulkRunning} onClick={() => runBulk('resume')}>{t('bulk.resume')}</Button>
              <Button size="sm" variant="danger" disabled={bulkRunning} onClick={() => setConfirmRemove(true)}>{t('bulk.remove')}</Button>
              <Button size="sm" variant="ghost" disabled={bulkRunning} onClick={() => setSelectedIds(new Set())}>{t('bulk.clear')}</Button>
              <span className="sw-count" aria-live="polite">{t('bulk.inView', { count: ordered.length })}</span>
            </div>
          )}

          {controllerLink}
          {refusal && <LocalOperatorRefusal refusal={refusal} onRetry={() => approve(refusal.id)} addToast={addToast} className="aw-refusal--page" testId="approve-refusal" />}
          <div className="wk-roster">
            <WorkerRoster
              rows={pagination.items}
              reasons={reasons}
              selectedIds={selectedIds}
              onSelectionChange={setSelectedIds}
              groupBy={groupBy}
              onApprove={approve}
              busyId={busyId}
              modelsByNode={modelsByNode}
              batch={batch}
              cluster={evictionCluster}
              now={now}
              local={pagination.page === 1 ? shownLocal : null}
            />
          </div>
          <div className="sw-pager">
            <span>{t('pager.page', { page: pagination.page, total: pagination.totalPages })}</span>
            <Button size="sm" aria-label={t('pager.previousAria')} disabled={pagination.page === 1} onClick={() => setPage(value => value - 1)}>{t('pager.previous')}</Button>
            <Button size="sm" aria-label={t('pager.nextAria')} disabled={pagination.page === pagination.totalPages} onClick={() => setPage(value => value + 1)}>{t('pager.next')}</Button>
          </div>
          <p className="wk-evict-line" data-testid="eviction-line">
            <Icon name="swap" />
            <span>
              {t('eviction.lineLead')}{' '}
              {evictionCluster !== null && <strong>{evictionCluster ? t('eviction.clusterOn') : t('eviction.clusterOff')}</strong>}{' '}
              {evictionTotals.override > 0 ? t('eviction.overrides', { count: evictionTotals.override }) : t('eviction.overridesNone')}
              {' '}
              <Link className="dk-link" to="/app/settings?group=memory#settings-field-distributed_memory_eviction">{t('eviction.change')}</Link>
            </span>
          </p>
        </>
      )}

      {shownView === 'map' && (
        <>
          <NodeMap nodes={chip === 'attention' ? nodes.filter(node => reasons.has(node.id)) : nodes} rows={replicas.state === 'loaded' ? replicas.rows : null} />
          <p className="sw-note sw-note--quiet">{t('map.note')}</p>
        </>
      )}

      {shownView === 'models' && <RunningModels nodes={nodes} replicas={replicas} addToast={addToast} />}

      {shownView === 'history' && (
        <>
          {capacity && (
            <section data-testid="cluster-memory">
              <CapacityChart memory={capacity} samples={summary?.samples} labelKey={capacity.kind === 'cluster-gpu' ? 'chart.titleClusterGpu' : 'chart.titleClusterRam'} />
            </section>
          )}
          <DaysHistory source="cluster" />
        </>
      )}

      <SplitDialogs m={m} addToast={addToast} />
      <ConfirmDialog
        open={confirmRemove}
        title={t('bulk.removeTitle')}
        message={t('bulk.removeMessage', { count: selectedIds.size })}
        confirmLabel={t('bulk.removeConfirm')}
        pendingLabel={t('bulk.removing')}
        pending={bulkRunning}
        danger
        onConfirm={() => runBulk('delete')}
        onCancel={() => setConfirmRemove(false)}
      />
      {updatePlan && (
        <NodeUpdateDialog
          entries={updatePlan}
          onClose={() => setUpdatePlan(null)}
          onSettled={() => { refetch(); summary?.refresh?.() }}
        />
      )}
    </AdminPage>
  )
}

// The sentence under the title, with the connectivity of the frontends beside it.
function ConnectivitySupporting({ text, settings }) {
  return (
    <span className="wk-supporting">
      <span>{text}</span>
      <ConnectivityPill settings={settings} />
    </span>
  )
}
