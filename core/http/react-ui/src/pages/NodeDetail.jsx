/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useOutletContext, useParams, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { nodesApi, settingsApi } from '../utils/api'
import { capacityReading, nodeLifecycleAction, vramReading } from '../utils/nodeFleet'
import { attentionOf, combinedMemoriesOf, isDown, leavePreview, memoryOf, shortPeer, updateTargets } from '../utils/swarm'
import { nodeConnections } from '../utils/workerRoster'
import { weightsInForce } from '../utils/connectionWeights'
import { hardwareOf, statusOf } from '../utils/workerStatus'
import { ageText, summarizeHistory } from '../utils/readings'
import { usePolling } from '../hooks/usePolling'
import { useReadingClock, useTelemetryHistory } from '../hooks/useTelemetryHistory'
import { useChartWindow } from '../hooks/useChartWindow'
import LiveThroughput from '../components/swarm/LiveThroughput'
import WindowPicker from '../components/swarm/WindowPicker'
import DaysHistory from '../components/swarm/DaysHistory'
import { useClusterSettings } from '../hooks/useClusterSettings'
import { useAuth } from '../context/AuthContext'
import { LIVE_POLL_MS, NO_VALUE, readNodeList, readTelemetry } from '../utils/nodeTelemetry'
import { useUpdates } from '../contexts/UpdatesContext'
import { entryOf } from '../utils/nodeUpdates'
import NodeUpdateDialog from '../components/updates/NodeUpdateDialog'
import PageLoading from '../components/PageLoading'
import { Button, StatusChip, Tabs } from '../components/ui'
import ConfirmDialog from '../components/ConfirmDialog'
import { useUnloadModel } from '../components/operate/useUnloadModel'
import { replicaLogsPath } from '../utils/entityLinks'
import ActionMenu from '../components/ActionMenu'
import CapacityEditor from '../components/nodes/CapacityEditor'
import NodeLimitsPane from '../components/nodes/NodeLimitsPane'
import NodeStorage, { NO_DRAFTS } from '../components/nodes/NodeStorage'
import UnsavedChangesGuard from '../components/UnsavedChangesGuard'
import KeyValueChips from '../components/nodes/KeyValueChips'
import { canEditEviction, clusterEviction } from '../components/nodes/nodeEviction'
import { formatBytes, formatVRAM, timeAgo } from '../components/nodes/nodeStatus'
import SwarmDialog from '../components/swarm/SwarmDialog'
import LeaveList from '../components/swarm/LeaveList'
import NodeEviction from '../components/swarm/NodeEviction'
import SplitServerSwitch from '../components/swarm/SplitServerSwitch'
import RouteHealth from '../components/swarm/RouteHealth'
import ReplicaTable from '../components/swarm/ReplicaTable'
import { FigureRow, MachineBand, rateFigures } from '../components/swarm/MachineBand'
import Icon from '../components/Icon'
import './swarm.css'
import './workers.css'

const TABS = ['backends', 'storage', 'history', 'logs', 'settings']
const TONES = { ok: 'ok', warn: 'warn', error: 'error', idle: 'idle' }

// One worker, as a page: whether it is well, the last hour of what it does,
// what is on it, and the things you can do to it. Draining shows what it would
// change before it does anything, and removing asks for the node's name. A
// failed poll keeps what the page had.
export default function NodeDetail() {
  const { id } = useParams()
  const navigate = useNavigate()
  const { addToast } = useOutletContext()
  const { t } = useTranslation('swarm')
  const { t: tu } = useTranslation('updates')
  const { t: tc } = useTranslation('cluster')
  const { isAdmin } = useAuth()
  const weights = useClusterSettings()
  const updates = useUpdates()
  const [updatePlan, setUpdatePlan] = useState(null)
  const [params, setParams] = useSearchParams()
  const [node, setNode] = useState(null)
  const [models, setModels] = useState([])
  const [backends, setBackends] = useState({ list: [], error: '' })
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [dialog, setDialog] = useState(null)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [confirmUnload, setConfirmUnload] = useState(null)
  const [confirmDeleteBackend, setConfirmDeleteBackend] = useState(null)
  // CapacityEditor awaits this: the page owns the dialog so it can phrase the
  // warning with the node's own numbers.
  const [confirmShrinkState, setConfirmShrinkState] = useState(null)
  const [cluster, setCluster] = useState({ nodes: null, rows: null, rules: null })
  const [clusterSettings, setClusterSettings] = useState(null)
  // What was typed in the Storage tab and not saved. The page holds it, so
  // looking at another tab does not lose it.
  const [storageDrafts, setStorageDrafts] = useState(NO_DRAFTS)

  // "config" is the name an old link may hold.
  const asked = params.get('tab') === 'config' ? 'settings' : params.get('tab')

  useEffect(() => {
    let live = true
    settingsApi.get().then(data => { if (live) setClusterSettings(data) }).catch(() => {})
    return () => { live = false }
  }, [])

  const refresh = useCallback(async ({ quiet = false } = {}) => {
    if (!quiet) { setLoading(true); setLoadError('') }
    try {
      const n = await nodesApi.get(id)
      const [m, b] = await Promise.allSettled([nodesApi.getModels(id), nodesApi.getBackends(id)])
      setNode(n)
      setLoadError('')
      // A read that fails keeps the last answer: a blip must not empty a table.
      if (m.status === 'fulfilled' && Array.isArray(m.value)) setModels(m.value)
      setBackends(current => {
        if (b.status === 'fulfilled') return { list: Array.isArray(b.value) ? b.value : [], error: '', read: true }
        return current.read ? current : { list: [], error: b.reason?.message || 'failed' }
      })
    } catch (err) {
      if (!quiet) {
        setNode(null)
        setLoadError(err.message || 'Unable to load node')
        addToast(t('toast.loadFailed', { message: err.message }), 'error')
      }
    } finally {
      if (!quiet) setLoading(false)
    }
  }, [id, addToast, t])

  // Another worker must not show what the last one had.
  useEffect(() => { setModels([]); setBackends({ list: [], error: '' }); refresh() }, [refresh])
  useEffect(() => { setStorageDrafts(NO_DRAFTS) }, [id])
  usePolling(() => refresh({ quiet: true }), LIVE_POLL_MS, { immediate: false, enabled: !!node })

  // The last hour of this worker's readings, while the page is open, and the
  // window the charts show.
  const measured = Boolean(node) && node?.node_type !== 'agent'
  const now = useReadingClock(Boolean(node?.telemetry?.live))
  const history = useTelemetryHistory(id, { enabled: measured })
  const charts = useChartWindow(id, history, { enabled: measured })

  // What a drain or a loss would change needs the other nodes, every loaded
  // replica and the rules. They are read once the node is known; if any read
  // fails the section says so rather than guessing.
  const nodeId = node?.id
  useEffect(() => {
    if (!nodeId) return undefined
    let cancelled = false
    ;(async () => {
      const [list, rows, rules] = await Promise.allSettled([nodesApi.list(), nodesApi.allModels(), nodesApi.listScheduling()])
      if (cancelled) return
      setCluster({
        nodes: list.status === 'fulfilled' ? readNodeList(list.value) : null,
        rows: rows.status === 'fulfilled' && Array.isArray(rows.value) ? rows.value : null,
        rules: rules.status === 'fulfilled' && Array.isArray(rules.value) ? rules.value : [],
      })
    })()
    return () => { cancelled = true }
  }, [nodeId, models.length])

  const reread = useCallback(() => refresh({ quiet: true }), [refresh])
  const everywhere = useUnloadModel({ addToast, onDone: reread })

  const confirmShrink = useCallback(ctx => new Promise(resolve => setConfirmShrinkState({ ...ctx, resolve })), [])

  const preview = useMemo(() => {
    if (!node || !cluster.nodes || !cluster.rows) return null
    return leavePreview({ node, rows: cluster.rows, nodes: cluster.nodes, rules: cluster.rules })
  }, [node, cluster])

  if (loading) return <div className="page loading-center"><PageLoading /></div>
  if (!node && loadError) {
    const notFound = loadError.includes('404') || loadError.toLowerCase().includes('not found')
    return (
      <div className="page sw-page" data-testid="node-error">
        <Link className="sw-back" to="/app/nodes"><Icon name="arrow-left" /> {t('detail.back')}</Link>
        <header className="sw-head">
          <h1 className="sw-title">{notFound ? t('detail.notFound') : t('detail.loadFailed')}</h1>
          <p className="sw-note">{notFound ? t('detail.notFoundSub') : loadError}</p>
        </header>
        {!notFound && (
          <div className="sw-error" role="alert">
            <Icon name="warning" />
            <span><strong>{t('detail.loadFailed')}</strong> {t('detail.loadFailedSub')}</span>
            <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm" onClick={() => void refresh()}>{t('detail.retry')}</button>
          </div>
        )}
      </div>
    )
  }
  if (!node) return <div className="page"><h1 className="sw-title">{t('detail.notFound')}</h1></div>

  const run = async (action, success) => {
    try {
      await action()
      addToast(success, 'success')
      return true
    } catch (e) {
      addToast(e.message, 'error')
      return false
    }
  }
  const approve = async () => { if (await run(() => nodesApi.approve(id), t('toast.approvedOne'))) refresh({ quiet: true }) }
  const resume = async () => { if (await run(() => nodesApi.resume(id), t('toast.resumed'))) refresh({ quiet: true }) }
  const drain = async () => {
    setBusy(true)
    const ok = await run(() => nodesApi.drain(id), t('toast.draining'))
    setBusy(false)
    setDialog(null)
    if (ok) refresh({ quiet: true })
  }
  const remove = async () => {
    setBusy(true)
    const ok = await run(() => nodesApi.delete(id), t('toast.removed'))
    setBusy(false)
    if (ok) navigate('/app/nodes')
  }
  const unload = async name => { if (await run(() => nodesApi.unloadModel(id, name), t('toast.unloaded', { name }))) refresh({ quiet: true }) }
  // An update is offered only when the read model says this node is behind or
  // differs for that backend, and it asks first: the worker stops the running
  // models of the backend. The dialog runs it and shows the result.
  const updateEntryOf = name => {
    const item = updates && updates.snapshot ? (updates.snapshot.items || []).find(i => i.kind === 'gallery' && i.name === name) : null
    const nodeRef = item ? (item.nodes || []).find(n => n.nodeId === id) : null
    if (!item || !nodeRef) return null
    const entry = entryOf(item, nodeRef)
    return entry.state === 'behind' || entry.state === 'differs' ? { ...entry, nodeName: node?.name || entry.nodeName } : null
  }
  const deleteBackend = async name => { if (await run(() => nodesApi.deleteBackend(id, name), t('toast.backendDeleted', { name }))) refresh({ quiet: true }) }
  const addLabel = async (k, v) => { try { await nodesApi.mergeLabels(id, { [k]: v }); refresh({ quiet: true }) } catch (e) { addToast(e.message, 'error') } }
  const delLabel = async k => { try { await nodesApi.deleteLabel(id, k); refresh({ quiet: true }) } catch (e) { addToast(e.message, 'error') } }

  const vram = vramReading(node)
  const ram = capacityReading(node.total_ram, node.available_ram)
  const disk = capacityReading(node.total_disk, node.available_disk)
  const cpuPercent = node.cpu_logical_cores > 0 && Number.isFinite(node.cpu_usage_percent) ? node.cpu_usage_percent : null
  const action = nodeLifecycleAction(node.status)
  const down = isDown(node)
  const pending = node.status === 'pending'
  const draining = node.status === 'draining'
  const isAgent = node.node_type === 'agent'
  const loadedCounts = {}
  models.forEach(m => { if (m.state === 'loaded') loadedCounts[m.model_name] = (loadedCounts[m.model_name] || 0) + 1 })
  const replicaCounts = {}
  models.forEach(m => { replicaCounts[m.model_name] = (replicaCounts[m.model_name] || 0) + 1 })
  const logTarget = m => replicaLogsPath(id, m.model_name, m.replica_index)
  const telemetry = readTelemetry(node, { down, now })
  // Token counters do not cover embeddings, audio, or image requests.
  const noActiveRequests = node.in_flight_count === 0 && !models.some(model => model.in_flight > 0)
  const seen = node.last_heartbeat ? timeAgo(node.last_heartbeat) : t('detail.never')
  const age = ts => ageText(ts, tc, now)
  const reasons = attentionOf([node]).get(node.id)
  const status = statusOf(node, reasons, t, { ageText: age, now })
  const summaryOfHour = history === undefined ? undefined : summarizeHistory(history)
  const untimed = Boolean(summaryOfHour && !summaryOfHour.seen.tps && summaryOfHour.untimed)
  // An agent worker runs no backends and keeps no models.
  const tabs = TABS.filter(key => !(isAgent && (key === 'backends' || key === 'storage')))
  const tab = tabs.includes(asked) ? asked : tabs[0]
  const setTab = value => setParams(current => {
    const next = new URLSearchParams(current)
    if (value === tabs[0]) next.delete('tab')
    else next.set('tab', value)
    return next
  }, { replace: true })
  const nodeUpdates = updateTargets({
    rows: updates?.rows, items: updates?.snapshot?.items, nodes: cluster.nodes || [node], selectedIds: new Set([node.id]),
  }).entries
  const connections = nodeConnections(node)
  const inForce = weightsInForce(weights.data)

  const figure = (key, label, value, sub, unit) => ({ id: key, label, value, sub, unit, dim: down })
  const notReported = (key, label) => figure(key, label, NO_VALUE, tc('reading.unreported'))
  const combinedMemory = isAgent ? [] : combinedMemoriesOf(node)
  const engineLabel = engine => t(`split.engine.${engine === 'mlx' ? 'mlx' : 'llama'}`)
  const splitMemoryNote = combinedMemory
    .map(c => t('detail.splitCapacityNote', { memory: formatBytes(c.total), engine: engineLabel(c.engine) }))
    .join(' · ')
  const figures = [
    ...(isAgent ? [] : rateFigures({ reading: telemetry, history, down, t: tc, now })),
    ...combinedMemory.map(c => figure(
      `capacity-${c.engine}`,
      t('detail.splitCapacityLabel', { engine: engineLabel(c.engine) }),
      formatBytes(c.total),
      t('detail.splitWorkers', { count: c.workers }),
    )),
    figure('flight', t('detail.inFlight'), String(node.in_flight_count ?? NO_VALUE)),
    cpuPercent === null
      ? notReported('cpu', 'CPU')
      : figure('cpu', 'CPU', String(Math.round(cpuPercent)), [
        tc('hardware.cores', { count: node.cpu_logical_cores }),
        Number.isFinite(node.cpu_load_1) ? t('detail.load', { load: node.cpu_load_1.toFixed(2) }) : null,
      ].filter(Boolean).join(' · '), '%'),
    ram ? figure('ram', 'RAM', formatVRAM(ram.used) || '0', tc('figure.of', { total: formatVRAM(ram.total) })) : notReported('ram', 'RAM'),
    // Free space on the worker's MODELS filesystem: a node can look healthy on
    // GPU memory while having nowhere to put the weights.
    disk ? figure('disk', t('detail.disk'), formatVRAM(disk.available) || '0', tc('figure.of', { total: formatVRAM(disk.total) })) : notReported('disk', t('detail.disk')),
  ]

  return (
    <div className="page sw-page wk-detail" data-testid="node-detail">
      <Link className="sw-back" to="/app/nodes"><Icon name="arrow-left" /> {t('detail.back')}</Link>

      <header className="wk-detail__head">
        <div className="wk-detail__lead">
          <div className="wk-detail__title">
            <h1 className="sw-title dk-mono">{node.name}</h1>
            <StatusChip tone={TONES[status.tone]} dot testId="detail-status">{status.word}</StatusChip>
            {node.split_server && <StatusChip tone="accent" testId="split-server-pill">{t('splitServer.label')}</StatusChip>}
            {(reasons || []).filter(reason => reason.startsWith('low')).map(reason => (
              <StatusChip key={reason} tone="warn">{t(`attention.${reason}`)}</StatusChip>
            ))}
          </div>
          <p className="wk-detail__meta">
            <span>{hardwareOf(node, t)}</span>
            {node.version && <span className="dk-mono">{node.version}</span>}
            <span>{t('detail.kind', { type: node.node_type || 'backend' })}</span>
            <span className="dk-mono">{node.address || node.id}</span>
            <span>{t('detail.seen', { when: seen })}</span>
          </p>
        </div>
        <div className="wk-detail__acts">
          {action === 'approve' && <Button variant="primary" icon="check" onClick={approve}>{t('actions.approve')}</Button>}
          {action === 'drain' && <Button icon="pause" onClick={() => setDialog('drain')}>{t('actions.drain')}</Button>}
          {action === 'resume' && <Button icon="play" onClick={resume}>{t('actions.resume')}</Button>}
          {nodeUpdates.length > 0 && <Button icon="arrow-up" onClick={() => setUpdatePlan(nodeUpdates)} data-testid="detail-update">{tc('inspector.update')}</Button>}
          <Button variant="danger-ghost" icon="trash" onClick={() => { setTyped(''); setDialog('remove') }}>{t('actions.remove')}</Button>
        </div>
      </header>

      {down && (
        <section className="sw-banner" data-level="error" role="status" data-testid="down-banner">
          <p><strong>{t('detail.down', { when: seen })}</strong> {t('detail.downSub')}</p>
          {!isAgent && (
            <section className="wk-detail__leave" aria-label={t('leave.titleLost')}>
              <h2 className="sw-h2">{t('leave.titleLost')} <span className="sw-badge-preview">{t('preview.label')}</span></h2>
              {preview === null ? <p className="sw-note">{t('leave.unavailable')}</p> : <LeaveList items={preview} lost />}
              <p className="sw-note sw-note--quiet">{t('leave.how')}</p>
            </section>
          )}
          <p className="sw-banner__more"><Link className="dk-link" to="/app/failover">{t('detail.seeFailover')}</Link></p>
        </section>
      )}
      {pending && (
        <section className="sw-banner" data-level="warn" role="status" data-testid="pending-banner">
          <p><strong>{t('detail.pending')}</strong> {t('detail.pendingSub')}</p>
        </section>
      )}
      {draining && (
        <section className="sw-banner" data-level="warn" role="status" data-testid="draining-banner">
          <p><strong>{t('detail.draining')}</strong> {t('detail.drainingSub')}</p>
          <p className="sw-banner__more" data-testid="draining-leaving">
            {node.leaving_replicas > 0
              ? t('detail.drainingLeaving', { count: node.leaving_replicas, time: node.drain_deadline ? new Date(node.drain_deadline).toLocaleTimeString() : NO_VALUE })
              : t('detail.drainingEmpty')}
          </p>
          {!isAgent && (
            <section className="wk-detail__leave" aria-label={t('leave.titleDraining')}>
              <h2 className="sw-h2">{t('leave.titleDraining')} <span className="sw-badge-preview">{t('preview.label')}</span></h2>
              {preview === null ? <p className="sw-note">{t('leave.unavailable')}</p> : <LeaveList items={preview} />}
              <p className="sw-note sw-note--quiet">{t('leave.how')}</p>
            </section>
          )}
        </section>
      )}

      {!isAgent && (
        <div className="wk-section">
          <LiveThroughput reading={telemetry} history={history} now={now} noActiveRequests={noActiveRequests} />
          <WindowPicker value={charts.window} onChange={charts.setWindow} stored={charts.stored} />
          <MachineBand
            lastSeen={Date.parse(node.last_heartbeat)}
            reading={telemetry} memory={memoryOf(node)} history={history} plotted={charts.plotted} window={charts.window} down={down} now={now}
            memoryNote={[vram?.detected ? t('detail.vramBudgetOf', { detected: formatVRAM(vram.detected) }) : null, splitMemoryNote].filter(Boolean).join(' · ') || null}
          />
        </div>
      )}
      <FigureRow items={figures} label={t('detail.resources')} />

      {!isAgent && (
        <section className="wk-section" aria-label={t('detail.runningModels')}>
          <h2 className="sw-h2">{t('detail.runningModels')}</h2>
          {models.length === 0
            ? <p className="sw-empty"><Icon name="cube" /> {t('detail.noModels')}</p>
            : (
              <ReplicaTable
                models={models} replicaCounts={replicaCounts} untimed={untimed} down={down} now={now}
                onLogs={model => navigate(logTarget(model))}
                onUnload={model => setConfirmUnload({ modelName: model.model_name, inFlight: model.in_flight ?? 0 })}
                onStop={(model, invoker) => everywhere.ask({ id: model.model_name, backend: model.backend_type, everywhere: true }, invoker)}
              />
            )}
          <p className="sw-note sw-note--quiet">{t('detail.placementNote')} <Link className="dk-link" to="/app/scheduling">{t('detail.placementLink')}</Link></p>
        </section>
      )}
      {everywhere.dialog}

      <Tabs
        className="sw-tabs"
        label={t('detail.tabs')}
        idPrefix="sw"
        value={tab}
        onChange={setTab}
        items={tabs.map(key => ({
          id: key,
          label: t(`detail.tab.${key}`),
          count: key === 'backends' && !backends.error ? backends.list.length : undefined,
        }))}
      />

      {tab === 'backends' && !isAgent && (
        <div className="dk-tabpanel" role="tabpanel" id="sw-panel-backends" aria-labelledby="sw-tab-backends" tabIndex={0}>
          <section aria-label={t('detail.installedBackends')} className="sw-section">
            <div className="sw-section__head">
              <p className="sw-note">{t('detail.backendsSub')}</p>
              <button type="button" className="dk-btn dk-btn--secondary dk-btn--sm" onClick={() => navigate(`/app/backends?target=${encodeURIComponent(id)}`)}><Icon name="plus" /> {t('detail.addBackend')}</button>
            </div>
            {backends.error ? (
              <div className="sw-error" role="alert"><Icon name="alert-circle" /><span>{t('detail.backendsFailed')}</span></div>
            ) : backends.list.length === 0 ? (
              <p className="sw-empty">{t('detail.noBackends')} <button type="button" className="dk-link sw-linkbtn" onClick={() => navigate(`/app/backends?target=${encodeURIComponent(id)}`)}>{t('detail.installOne')}</button></p>
            ) : (
              <div className="dk-table-wrap sw-wrap">
                <table className="dk-table sw-table">
                  <caption className="dk-sr-only">{t('detail.installedBackends')}</caption>
                  <thead>
                    <tr>
                      <th scope="col">{t('detail.name')}</th>
                      <th scope="col">{t('detail.source')}</th>
                      <th scope="col" className="dk-hide-phone">{t('detail.installed')}</th>
                      <th scope="col" className="dk-table-actions"><span className="dk-sr-only">{t('detail.actions')}</span></th>
                    </tr>
                  </thead>
                  <tbody>
                    {backends.list.map(backend => (
                      <tr key={backend.name} data-row>
                        <td><span className="dk-table-name dk-mono">{backend.name}</span></td>
                        <td><span className="dk-chip dk-chip--sm">{backend.is_system ? t('detail.system') : t('detail.gallery')}</span></td>
                        <td className="dk-hide-phone dk-mono">{backend.installed_at ? timeAgo(backend.installed_at) : '—'}</td>
                        <td className="dk-table-actions">
                          {!backend.is_system && (
                            <ActionMenu compact ariaLabel={`${backend.name} backend actions`} triggerLabel={`Actions for backend ${backend.name}`} items={[
                              ...(updateEntryOf(backend.name) ? [
                                { key: 'upgrade', icon: 'arrow-up', label: tu('row.update'), onClick: () => setUpdatePlan([updateEntryOf(backend.name)]) },
                                { divider: true },
                              ] : []),
                              { key: 'delete', icon: 'trash', label: t('detail.deleteBackend'), danger: true, onClick: () => setConfirmDeleteBackend({ backend: backend.name }) },
                            ]} />
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </div>
      )}

      {tab === 'storage' && !isAgent && (
        <div className="dk-tabpanel" role="tabpanel" id="sw-panel-storage" aria-labelledby="sw-tab-storage" tabIndex={0}>
          <NodeStorage key={id} node={node} drafts={storageDrafts} setDrafts={setStorageDrafts} addToast={addToast} />
        </div>
      )}

      {tab === 'history' && !isAgent && (
        <div className="dk-tabpanel" role="tabpanel" id="sw-panel-history" aria-labelledby="sw-tab-history" tabIndex={0}>
          <DaysHistory source={id} />
        </div>
      )}

      {tab === 'logs' && (
        <div className="dk-tabpanel" role="tabpanel" id="sw-panel-logs" aria-labelledby="sw-tab-logs" tabIndex={0}>
          <section aria-label={t('detail.tab.logs')} className="sw-section">
            <p className="sw-note">{t('detail.logsSub')}</p>
            {models.length === 0 ? (
              <p className="sw-empty">{t('detail.noLogs')}</p>
            ) : (
              <ul className="sw-loglinks">
                {models.map(model => {
                  const n = (model.replica_index ?? 0) + 1
                  return (
                    <li key={model.id || `${model.model_name}#${model.replica_index}`}>
                      <Link className="dk-link dk-mono" to={logTarget(model)}>
                        {model.model_name}{replicaCounts[model.model_name] > 1 ? ` · ${t('detail.replicaShort', { n })}` : ''}
                      </Link>
                      <span className="sw-count">{t(`modelState.${model.state}`, model.state)}</span>
                    </li>
                  )
                })}
              </ul>
            )}
          </section>
        </div>
      )}

      {tab === 'settings' && (
        <div className="dk-tabpanel" role="tabpanel" id="sw-panel-settings" aria-labelledby="sw-tab-settings" tabIndex={0}>
          <div className="wk-settings" aria-label={t('detail.config')} role="group">
            <section aria-label={tc('inspector.connections')} data-testid="inspector-connections">
              <h2 className="sw-h2">{tc('inspector.connections')}</h2>
              {connections.length === 0
                ? <p className="sw-note">{tc('inspector.noConnections')}</p>
                : <ul className="wk-routes">{connections.map(connection => <RouteHealth key={connection.key} connection={connection} node={node} weight={inForce[connection.kind]} />)}</ul>}
              {node.peer_id && <p className="wk-route__line dk-mono" title={node.peer_id}>{t('inspector.peer')}: {shortPeer(node.peer_id)}</p>}
              <SplitServerSwitch node={node} nodes={cluster.nodes || [node]} onChanged={() => refresh({ quiet: true })} addToast={addToast} />
            </section>
            <section>
              <h2 className="sw-h2">{t('detail.labels')}</h2>
              <p className="sw-note">{t('detail.labelsSub')}</p>
              <KeyValueChips
                pairs={Object.fromEntries(Object.entries(node.labels || {}).filter(([key]) => key !== 'node.replica-slots'))}
                onAdd={addLabel}
                onRemove={delLabel}
                placeholderKey="key"
                placeholderValue="value"
                ariaLabel="Node labels"
              />
            </section>
            {!isAgent && (
              <section>
                <h2 className="sw-h2">{t('detail.replicaCap')}</h2>
                <p className="sw-note">{t('detail.replicaCapSub')}</p>
                <CapacityEditor node={node} loadedModelCounts={loadedCounts} confirmShrink={confirmShrink} addToast={addToast} onUpdate={() => refresh({ quiet: true })} />
              </section>
            )}
            {!isAgent && (
              <section>
                <NodeEviction node={node} cluster={clusterEviction(clusterSettings, cluster.nodes || [node])} canEdit={canEditEviction(isAdmin)} onChanged={() => refresh({ quiet: true })} addToast={addToast} />
              </section>
            )}
            {!isAgent && (
              <section className="wk-settings__wide">
                <h2 className="sw-h2">{t('limits.title')}</h2>
                <p className="sw-note">{t('limits.sub')}</p>
                <NodeLimitsPane node={node} addToast={addToast} />
              </section>
            )}
          </div>
        </div>
      )}

      <UnsavedChangesGuard when={Object.values(storageDrafts).some(d => Object.keys(d).length > 0)} />

      {dialog === 'drain' && (
        <SwarmDialog
          testId="drain-dialog"
          title={t('drain.title', { name: node.name })}
          desc={t('drain.desc')}
          pending={busy}
          onClose={() => setDialog(null)}
          foot={<>
            <button type="button" className="dk-btn dk-btn--secondary" disabled={busy} onClick={() => setDialog(null)}>{t('actions.cancel')}</button>
            <button type="button" className="dk-btn dk-btn--primary sw-dialog__primary" disabled={busy} onClick={drain}>{busy ? t('drain.pending') : t('drain.confirm')}</button>
          </>}
        >
          <p className="sw-badge-preview sw-badge-preview--block">{t('preview.label')}</p>
          {preview === null ? <p className="sw-note">{t('leave.unavailable')}</p> : <LeaveList items={preview} />}
          <p className="sw-note sw-note--quiet">{t('leave.how')}</p>
          <p className="sw-note sw-note--quiet">{t('drain.undo')}</p>
        </SwarmDialog>
      )}

      {dialog === 'remove' && (
        <SwarmDialog
          testId="remove-dialog"
          role="alertdialog"
          title={t('remove.title', { name: node.name })}
          desc={t('remove.desc')}
          pending={busy}
          onClose={() => setDialog(null)}
          foot={<>
            <button type="button" className="dk-btn dk-btn--secondary" disabled={busy} onClick={() => setDialog(null)}>{t('actions.cancel')}</button>
            <button type="button" className="dk-btn dk-btn--danger" disabled={busy || typed !== node.name} onClick={remove}>{busy ? t('remove.pending') : t('remove.confirm')}</button>
          </>}
        >
          {models.length > 0 && <p className="sw-note">{t('remove.impact', { count: models.length })}</p>}
          <div className="dk-field">
            <label className="dk-label" htmlFor="sw-remove-name">{t('remove.type', { name: node.name })}</label>
            <input
              id="sw-remove-name"
              className="dk-input dk-input--mono"
              autoComplete="off"
              value={typed}
              onChange={e => setTyped(e.target.value)}
              onKeyDown={e => { if (e.key === 'Enter' && typed === node.name && !busy) { e.preventDefault(); remove() } }}
            />
          </div>
        </SwarmDialog>
      )}

      <ConfirmDialog
        open={!!confirmUnload}
        title={t('unload.title')}
        message={
          confirmUnload
            ? confirmUnload.inFlight > 0
              ? t('unload.busy', { name: confirmUnload.modelName, count: confirmUnload.inFlight })
              : t('unload.message', { name: confirmUnload.modelName, node: node.name })
            : ''
        }
        confirmLabel={t('unload.confirm')}
        danger={confirmUnload?.inFlight > 0}
        onConfirm={() => { if (confirmUnload) unload(confirmUnload.modelName); setConfirmUnload(null) }}
        onCancel={() => setConfirmUnload(null)}
      />

      {updatePlan && (
        <NodeUpdateDialog
          entries={updatePlan}
          onClose={() => setUpdatePlan(null)}
          onSettled={() => refresh({ quiet: true })}
        />
      )}

      <ConfirmDialog
        open={!!confirmDeleteBackend}
        title={t('backendDelete.title')}
        message={confirmDeleteBackend ? t('backendDelete.message', { backend: confirmDeleteBackend.backend, node: node.name }) : ''}
        confirmLabel={t('backendDelete.confirm')}
        danger
        onConfirm={() => { if (confirmDeleteBackend) deleteBackend(confirmDeleteBackend.backend); setConfirmDeleteBackend(null) }}
        onCancel={() => setConfirmDeleteBackend(null)}
      />

      <ConfirmDialog
        open={!!confirmShrinkState}
        title={t('shrink.title')}
        message={confirmShrinkState ? t('shrink.message', { name: node.name, loaded: confirmShrinkState.currentLoaded, value: confirmShrinkState.newValue }) : ''}
        confirmLabel={t('shrink.confirm')}
        onConfirm={() => { confirmShrinkState?.resolve(true); setConfirmShrinkState(null) }}
        onCancel={() => { confirmShrinkState?.resolve(false); setConfirmShrinkState(null) }}
      />
    </div>
  )
}
