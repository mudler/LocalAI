/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useOperateSummary } from '../contexts/OperateSummaryContext'
import { useUpdates } from '../contexts/UpdatesContext'
import { useActivityFeed } from '../hooks/useActivityFeed'
import { useUpgradeRun } from '../hooks/useUpgradeRun'
import { useOperationActions, isRetryable } from '../hooks/useOperationActions'
import { retryLoad } from '../utils/retryLoad'
import { reasonText } from '../utils/loadFailure'
import { adminUsersApi, backendRunsApi, loadOutcomesApi, updateRunsApi } from '../utils/api'
import { useLoadReasons } from '../hooks/useLoadReasons'
import { modelLogsOn } from '../utils/entityLinks'
import { isFirstRun, MEMORY_WARN, statusHeadline } from '../utils/operateStatus'
import { formatBytes } from '../utils/format'
import { cssVars, gbLabel } from '../utils/modelLedger'
import { runKeys } from '../utils/upgradeRun'
import { countOutcomes, groupByDay, historyEntries, worstOutcome } from '../utils/changes'
import { crashText } from '../components/logs/LogCrash'
import AdminPage from '../components/admin/AdminPage'
import RunningList from '../components/changes/RunningList'
import CancelUndo from '../components/changes/CancelUndo'
import Who from '../components/changes/Who'
import { useRunning } from '../components/changes/useRunning'
import { countWords, entryTitle, OUTCOME_LOOK, useTimeWords } from '../components/changes/words'
import Icon from '../components/Icon'
import { Button, LoadError, StatusChip } from '../components/ui'
import './admin-overview.css'

// The Administration landing answers "is everything all right": what needs a
// person, each row with the button that deals with it; what runs now; a card
// each for the models, the machine (or the cluster) and the traffic; and the
// last changes. Every number is one the summary already holds
// (OperateSummaryContext). A card whose data does not exist is left out rather
// than drawn empty, and one whose calls failed says so: it never shows the
// empty answer in their place.

const NAMES_SHOWN = 3
const ROWS_SHOWN = 5
const NO_NAMES = new Map()
const names = (t, list) => [...list.slice(0, NAMES_SHOWN), ...(list.length > NAMES_SHOWN ? [t('overview.more', { count: list.length - NAMES_SHOWN })] : [])].join(', ')
const person = u => u.name || u.email
// What is down first, then what failed, then what waits for an answer.
const RANK = { 'node-unhealthy': 0, 'load-failed': 1, 'backend-crashed': 2, 'operation-failed': 3, 'run-attention': 4, 'update-held': 5, 'signups-waiting': 6 }
const LOOK = {
  'signups-waiting': { tone: 'warn', icon: 'users' },
  'update-held': { tone: 'warn', icon: 'lock' },
  'run-attention': { tone: 'warn', icon: 'warning' },
}
const PROBLEM = { tone: 'error', icon: 'warning' }

export default function AdminOverview() {
  const { t, i18n } = useTranslation('operate')
  const { t: tu } = useTranslation('updates')
  const { t: tc } = useTranslation('changes')
  const { addToast } = useOutletContext() || {}
  const summary = useOperateSummary()
  const updates = useUpdates()
  const feed = useActivityFeed()
  const actions = useOperationActions(addToast)
  const [pending, setPending] = useState(() => new Set())

  const ready = Boolean(summary?.ready)
  const attention = useMemo(
    () => [...(summary?.attention || [])].sort((a, b) => (RANK[a.kind] ?? 9) - (RANK[b.kind] ?? 9)),
    [summary?.attention],
  )
  const reasons = useLoadReasons(attention)
  const operations = useMemo(() => summary?.operations || [], [summary?.operations])
  const nodes = useMemo(() => summary?.nodes || [], [summary?.nodes])
  const distributed = summary?.distributed === true
  const traces = summary?.traces
  const loaded = summary?.loadedModels
  const refresh = summary?.refresh
  const errors = summary?.errors || {}
  const unread = summary?.unread || []
  const retry = summary?.retry
  const userNames = summary?.userNames || NO_NAMES

  const { fetchHistory } = feed
  useEffect(() => { fetchHistory() }, [fetchHistory])
  const upgrade = useUpgradeRun({ installed: updates?.addons?.installed, onEnded: () => updates?.refresh?.() })
  const running = useRunning({ upgrade, feed, rows: updates?.rows, userNames, addToast })

  // What the run already does is not waiting for anyone.
  const inThisRun = useMemo(() => runKeys(running.list.run), [running.list.run])
  // The summary reads the runs on its own clock; a run that starts or ends here
  // is read at once.
  useEffect(() => { refresh?.() }, [upgrade.running, refresh])

  // An unread cluster or operations list could hide a running install, so
  // neither allows calling this a first run.
  const firstRun = ready && !errors.nodes && !errors.operations && isFirstRun({
    backends: summary?.installed?.backends,
    models: summary?.installed?.models,
    operations,
    loaded: loaded?.length || 0,
  })
  const headline = statusHeadline({ needs: attention.length, looking: 0, firstRun, unread: unread.length > 0 })
  const unreadNames = new Intl.ListFormat(i18n?.language, { type: 'conjunction' })
    .format(unread.map(source => t(`overview.sources.${source}`)))

  const markPending = (key, on) => setPending(current => {
    const next = new Set(current)
    if (on) next.add(key)
    else next.delete(key)
    return next
  })
  const run = useCallback(async (key, work) => {
    markPending(key, true)
    try {
      await work()
      await refresh?.()
    } finally {
      markPending(key, false)
    }
  }, [refresh])

  const approve = (item) => run(item.id, async () => {
    try {
      await Promise.all(item.users.map(u => adminUsersApi.setStatus(u.id, 'active')))
      addToast?.(t('overview.approved', { count: item.users.length }), 'success')
    } catch (err) {
      addToast?.(t('overview.approveFailed', { message: err.message }), 'error')
    }
  })

  const tryAgain = (item) => run(item.id, () => retryLoad(item.model, t, addToast))
  const dismissLoad = (item) => run(item.id, async () => {
    try {
      await Promise.all(item.outcomes.map(o => loadOutcomesApi.dismiss(o)))
    } catch (err) {
      // 409: it failed again since this page was read. The refresh shows that one.
      if (err.status !== 404 && err.status !== 409) addToast?.(t('overview.dismissFailed', { message: err.message }), 'error')
    }
  })
  const dismissCrash = (item) => run(item.id, async () => {
    // 404: the server no longer has the record. The refresh drops the row.
    const answers = await Promise.allSettled(item.crashes.map(r => backendRunsApi.dismiss(r)))
    const failed = answers.find(a => a.status === 'rejected' && a.reason?.status !== 404)
    if (failed) addToast?.(t('overview.dismissFailed', { message: failed.reason.message }), 'error')
  })
  // The failed jobs of the run go with it, or each would come back as a
  // failure of its own.
  const dismissRun = (item) => run(item.id, async () => {
    try {
      await updateRunsApi.dismiss(item.runId)
      await Promise.all(item.jobs.map(job => actions.dismiss(job)))
    } catch (err) {
      if (err.status !== 404) addToast?.(t('overview.dismissFailed', { message: err.message }), 'error')
    }
  })

  // Neither a scope nor a worker count can be given while the workers are unread.
  const scope = !ready || errors.nodes || headline.kind === 'unknown' ? null
    : distributed ? t('status.scopeCluster', { count: nodes.length }) : t('status.scopeSingle')
  const sentence = !ready
    ? t('status.headline.loading')
    : headline.kind === 'unknown' ? t('status.headline.unknown', { sources: unreadNames })
      : headline.kind === 'partial' ? t('status.headline.partial', { count: headline.count })
        : firstRun ? t('status.headline.firstRun') : t(`status.headline.${headline.kind === 'looking' ? 'ok' : headline.kind}`, { count: headline.count })
  const work = ready && running.live > 0 ? ` ${t('overview.running', { count: running.live })}` : ''
  // A failed probe leaves the mode unknown; only a cluster has workers to miss.
  const cluster = distributed || Boolean(errors.nodes)

  return (
    <AdminPage
      className="ov-page"
      data-testid="operate-overview"
      aria-busy={!ready}
      title={t('overview.title')}
      supporting={(
        <span data-testid="operate-headline" data-kind={!ready ? 'loading' : firstRun ? 'firstRun' : headline.kind}>
          {scope ? `${scope}. ` : ''}{sentence}{work}
        </span>
      )}
      action={firstRun ? (
        <div className="ov-first" data-testid="operate-first-run">
          <Button to="/app/models">{t('status.firstRunModels')}</Button>
          <Button variant="primary" icon="download" to="/app/backends?view=catalog">{t('status.firstRunBackend')}</Button>
        </div>
      ) : null}
    >
      {firstRun && <p className="ov-note">{t('status.firstRunBody')}</p>}

      {!firstRun && (
        <section className="ov-card ov-needs" aria-labelledby="ov-needs-h" data-testid="operate-needs">
          <header className="ov-card__head">
            <h2 className="ov-card__title" id="ov-needs-h">
              {t('status.rows.needs')}
              {attention.length > 0 && <span className="ov-count" data-testid="operate-needs-count">{attention.length}</span>}
            </h2>
          </header>
          {ready && unread.length > 0 && (
            <LoadError className="ov-load-error" nothingChanged={false} title={t('overview.needsUnknown')} onRetry={retry} testId="overview-needs-error">
              {t('overview.needsUnread', { sources: unreadNames, message: errors[unread[0]] })}
            </LoadError>
          )}
          {!ready ? (
            <p className="ov-empty"><span className="dk-skeleton dk-skeleton--line" /></p>
          ) : attention.length === 0 ? (
            unread.length === 0 && <p className="ov-empty" data-testid="operate-attention-clear">{t('needs.clear')}</p>
          ) : (
            <ul className="ov-rows">
              {attention.map(item => {
                const op = item.kind === 'operation-failed' ? operations.find(o => `op:${o.id || o.uid || o.name}` === item.id) : null
                const look = LOOK[item.kind] || PROBLEM
                return (
                  <li key={item.id} className="ov-row" data-testid="operate-attention-item" data-kind={item.kind}>
                    <span className="ov-row__icon" data-tone={look.tone}><Icon name={look.icon} aria-hidden="true" /></span>
                    <div className="ov-row__text">
                      <strong>
                        {item.kind === 'operation-failed' && t('needs.operationFailed', { name: item.name })}
                        {item.kind === 'node-unhealthy' && t('needs.nodeUnhealthy', { name: item.name })}
                        {item.kind === 'load-failed' && loadTitle(t, item)}
                        {item.kind === 'backend-crashed' && crashTitle(t, item)}
                        {item.kind === 'update-held' && t('needs.updateHeld', { name: item.name, version: item.version })}
                        {item.kind === 'run-attention' && t('needs.runAttention', { count: item.count })}
                        {item.kind === 'signups-waiting' && t('overview.signups', { count: item.count })}
                      </strong>
                      <span className={['load-failed', 'backend-crashed', 'operation-failed'].includes(item.kind) ? 'ov-row__error' : undefined}>
                        {item.kind === 'load-failed' && reasons[item.id] && reasonText(t, reasons[item.id])}
                        {item.kind === 'backend-crashed' && crashText(t, item.run)}
                        {item.kind === 'update-held' && t('needs.updateHeldBody')}
                        {item.kind === 'run-attention' && names(t, item.names)}
                        {item.kind === 'signups-waiting' && names(t, item.users.map(person))}
                        {(item.kind === 'operation-failed' || item.kind === 'node-unhealthy') && item.detail}
                      </span>
                    </div>
                    <div className="ov-row__acts">
                      {item.kind === 'node-unhealthy' && (
                        <Button size="sm" to={`/app/nodes/${encodeURIComponent(item.node)}`}>{t('overview.openWorker')}</Button>
                      )}
                      {item.kind === 'load-failed' && (
                        <>
                          <Button size="sm" to={modelLogsOn(item.model, item.outcomes.length === 1 ? item.outcomes[0].node_id : '')} data-testid="overview-open-log">{t('overview.openLog')}</Button>
                          {/* A load is answered by the worker that has the model, so it retries nothing. */}
                          {item.outcomes.length >= item.wanted && <Button size="sm" variant="ghost" busy={pending.has(item.id)} onClick={() => tryAgain(item)}>{t('logs.failure.retry')}</Button>}
                          <Button size="sm" variant="ghost" disabled={pending.has(item.id)} onClick={() => dismissLoad(item)}>{t('activity.dismiss')}</Button>
                        </>
                      )}
                      {item.kind === 'backend-crashed' && (
                        <>
                          <Button size="sm" to={modelLogsOn(item.model, item.run.node_id)} data-testid="overview-open-crash">{t('overview.openLog')}</Button>
                          {item.down && <Button size="sm" variant="ghost" busy={pending.has(item.id)} onClick={() => tryAgain(item)}>{t('logs.crash.load')}</Button>}
                          <Button size="sm" variant="ghost" disabled={pending.has(item.id)} onClick={() => dismissCrash(item)}>{t('activity.dismiss')}</Button>
                        </>
                      )}
                      {item.kind === 'operation-failed' && op && (
                        <>
                          {isRetryable(op) && (
                            <Button size="sm" busy={pending.has(item.id)} disabled={pending.has(item.id)} onClick={() => run(item.id, () => actions.retry(op))}>
                              {t('activity.retry')}
                            </Button>
                          )}
                          <Button size="sm" variant="ghost" onClick={() => actions.dismiss(op.jobID)}>{t('activity.dismiss')}</Button>
                        </>
                      )}
                      {item.kind === 'update-held' && (
                        <Button size="sm" to="/app/changes?tab=available&filter=needs-you" data-testid="operate-review-updates">{tu('row.review')}</Button>
                      )}
                      {item.kind === 'run-attention' && (
                        <>
                          <Button size="sm" to={`/app/changes?tab=history&run=${encodeURIComponent(item.runId)}`} data-testid="overview-open-run">{tu('row.review')}</Button>
                          <Button size="sm" variant="ghost" disabled={pending.has(item.id)} onClick={() => dismissRun(item)}>{t('activity.dismiss')}</Button>
                        </>
                      )}
                      {item.kind === 'signups-waiting' && (
                        <>
                          <Button size="sm" busy={pending.has(item.id)} disabled={pending.has(item.id)} onClick={() => approve(item)} data-testid="overview-approve">
                            {item.count > 1 ? t('overview.approveAll') : t('overview.approve')}
                          </Button>
                          <Button size="sm" variant="ghost" to="/app/users">{tu('row.review')}</Button>
                        </>
                      )}
                    </div>
                  </li>
                )
              })}
            </ul>
          )}
        </section>
      )}

      {ready && !firstRun && (
        <>
          <section className="ov-card" aria-labelledby="ov-now-h" data-testid="overview-now">
            <CardHead id="ov-now-h" title={t('overview.happening')} to="/app/changes?tab=running" link={t('overview.seeRunning')} />
            {running.count > 0
              ? <RunningList {...running.list} />
              : !errors.operations && <p className="ov-empty" data-testid="overview-now-none">{t('overview.nothingRunning')}</p>}
            <CanStart rows={(updates?.rows || []).filter(r => !inThisRun.has(r.id))} />
          </section>

          <div className="ov-cards">
            <section className="ov-card" aria-labelledby="ov-models-h" data-testid="overview-models">
              <CardHead id="ov-models-h" title={t('overview.models')} to="/app/models" link={t('overview.openModels')} />
              {errors.models || (cluster ? errors.replicas || errors.nodes : errors.system) ? (
                <LoadError className="ov-load-error" nothingChanged={false} title={t('overview.modelsFailed')} onRetry={retry} testId="overview-models-error" />
              ) : (
                <ModelsBody t={t} loaded={loaded} replicas={summary?.replicas} distributed={distributed} shared={nodes.some(n => n.local)} installed={summary?.installed?.models} />
              )}
            </section>

            <section className="ov-card" aria-labelledby="ov-cluster-h" data-testid="overview-cluster">
              <CardHead id="ov-cluster-h" title={cluster ? t('overview.cluster') : t('overview.machine')} to="/app/nodes" link={cluster ? t('overview.openWorkers') : t('overview.openMachine')} />
              {errors.nodes || (!cluster && errors.resources) ? (
                <LoadError className="ov-load-error" nothingChanged={false} title={cluster ? t('overview.workersFailed') : t('overview.machineFailed')} onRetry={retry} testId="overview-cluster-error" />
              ) : distributed ? <ClusterBody t={t} nodes={nodes} /> : <MachineBody t={t} resources={summary?.resources} />}
              {!errors.nodes && <DiskLine t={t} disk={summary?.resources?.disk} />}
            </section>

            <section className="ov-card" aria-labelledby="ov-traffic-h" data-testid="overview-traffic">
              <CardHead id="ov-traffic-h" title={t('overview.traffic', { hours: traces?.window_hours || 24 })} to="/app/usage" link={t('overview.openUsage')} />
              {errors.traces ? (
                <LoadError className="ov-load-error" nothingChanged={false} title={t('overview.trafficFailed')} onRetry={retry} testId="overview-traffic-error" />
              ) : (
                <TrafficBody t={t} traces={traces} />
              )}
            </section>
          </div>

          <section className="ov-card" aria-labelledby="ov-recent-h" data-testid="overview-recent">
            <CardHead id="ov-recent-h" title={t('overview.recent')} to="/app/changes?tab=history" link={t('overview.allChanges')} />
            {(errors.runs || feed.historyError) && (
              <LoadError className="ov-load-error" nothingChanged={false} title={t('overview.recentFailed')} onRetry={() => { retry?.(); fetchHistory() }} testId="overview-recent-error" />
            )}
            <RecentBody runs={summary?.runs} records={feed.history} operations={feed.operations} userNames={userNames} failed={Boolean(errors.runs || feed.historyError)} tc={tc} t={t} />
          </section>
        </>
      )}
      <CancelUndo undo={running.undo} />
    </AdminPage>
  )
}

const crashTitle = (t, { model, run, repeated }) => (repeated ? t('needs.crashedRepeated', { name: model, count: repeated })
  : run.node_name ? t('needs.crashedOn', { name: model, worker: run.node_name }) : t('needs.crashed', { name: model }))

function CardHead({ id, title, to, link }) {
  return (
    <header className="ov-card__head">
      <h2 className="ov-card__title" id={id}>{title}</h2>
      <Link className="dk-link" to={to}>{link}</Link>
    </header>
  )
}

// "x did not start on gpu-1", or how many of its workers fail.
function loadTitle(t, { model, outcomes, wanted }) {
  if (wanted > 1) return t('needs.loadFailing', { name: model, failed: outcomes.length, count: wanted })
  const worker = outcomes[0].node_name || outcomes[0].node_id
  return worker ? t('needs.loadFailedOn', { name: model, worker }) : t('needs.loadFailed', { name: model })
}

// The updates that can start, in one quiet line: they are news, not a problem.
function CanStart({ rows }) {
  const { t } = useTranslation('operate')
  const ready = rows.filter(r => r.state === 'ready')
  if (ready.length === 0) return null
  // The automatic update skips a release that did not start before.
  const own = ready.filter(r => r.covered && !r.heldBack && !r.onHold)
  const mine = ready.filter(r => !own.includes(r))
  return (
    <p className="ov-foot" data-testid="overview-can-start">
      <Icon name="arrow-up" aria-hidden="true" />
      <span className="ov-foot__text">
        {[
          t('overview.canStart', { count: ready.length }),
          own.length > 0 && t('overview.automatic', { names: names(t, own.map(r => r.name)) }),
          mine.length > 0 && t('overview.waitForYou', { names: names(t, mine.map(r => r.name)) }),
        ].filter(Boolean).join(' ')}
      </span>
      <Link className="dk-link" to="/app/changes">{t('overview.seeUpdates')}</Link>
    </p>
  )
}

function Stat({ label, value, unit, tone }) {
  return (
    <div className="ov-stat" data-tone={tone}>
      <dt>{label}</dt>
      <dd><strong>{value}</strong>{unit && <span>{unit}</span>}</dd>
    </div>
  )
}

const down = node => node?.healthy === false || ['unhealthy', 'down', 'offline', 'error'].includes(String(node?.status || '').toLowerCase())

// The models in memory. On a cluster a model counts once for each worker that
// has it, and the list says on how many workers it is.
function ModelsBody({ t, loaded, replicas, distributed, shared, installed }) {
  let rows
  let count
  if (distributed) {
    const up = (replicas || []).filter(r => r.state === 'loaded' || r.state === 'idle')
    const byModel = new Map()
    for (const r of up) byModel.set(r.model_name, (byModel.get(r.model_name) || new Set()).add(r.node_id))
    count = up.length
    rows = [...byModel].sort((a, b) => b[1].size - a[1].size || a[0].localeCompare(b[0]))
      .map(([name, workers]) => ({ name, note: t(shared ? 'overview.onMachines' : 'overview.onWorkers', { count: workers.size }) }))
  } else {
    count = (loaded || []).length
    rows = (loaded || []).map(m => ({ name: m.id, note: m.process?.rss_bytes > 0 ? `${t('overview.ram')} ${formatBytes(m.process.rss_bytes)}` : '' }))
  }
  return (
    <>
      <dl className="ov-stats">
        <Stat label={t('overview.loaded')} value={count} />
        {installed != null && <Stat label={t('overview.installed')} value={installed} />}
      </dl>
      {rows.length > 0 && (
        <ul className="ov-list" aria-label={t('overview.loaded')}>
          {rows.slice(0, ROWS_SHOWN).map(row => <li key={row.name}><span className="ov-list__name dk-mono">{row.name}</span><span>{row.note}</span></li>)}
          {rows.length > ROWS_SHOWN && <li><span>{t('overview.more', { count: rows.length - ROWS_SHOWN })}</span></li>}
        </ul>
      )}
    </>
  )
}

function Meter({ name, label, used, total, note, tone }) {
  const pct = total > 0 ? Math.min(100, (used / total) * 100) : 0
  return (
    <li className="ov-meter" data-tone={tone}>
      <span className="ov-meter__name">{name}</span>
      <span className="dk-meter" role="img" aria-label={label}>
        <span className="dk-meter-seg" style={cssVars({ '--dk-w': `${pct.toFixed(1)}%` })} />
      </span>
      <span className="ov-meter__fig">{note || `${Math.round(pct)}%`}</span>
    </li>
  )
}

function ClusterBody({ t, nodes }) {
  const online = nodes.filter(n => !down(n)).length
  const flight = nodes.reduce((sum, n) => sum + (Number(n.in_flight_count) || 0), 0)
  // The workers that are down first: they are why someone looks here.
  const metered = nodes.filter(n => down(n) || n.total_vram > 0 || n.total_ram > 0).sort((a, b) => down(b) - down(a))
  return (
    <>
      <dl className="ov-stats">
        <Stat label={t('overview.online')} value={online} unit={t('overview.ofTotal', { total: nodes.length })} tone={online < nodes.length ? 'warn' : undefined} />
        <Stat label={t('overview.inFlight')} value={flight} />
      </dl>
      {metered.length > 0 && (
        <ul className="ov-meters" aria-label={t('capacity.nodes')}>
          {metered.slice(0, ROWS_SHOWN).map(node => {
            const name = node.local ? t('nav:items.thisMachine') : node.name || node.id
            // The memory of a worker that is down is an old reading.
            if (down(node)) return <Meter key={node.id || name} name={name} label={`${name}: ${t('overview.down')}`} used={0} total={0} note={t('overview.down')} tone="warn" />
            const total = node.total_vram > 0 ? node.total_vram : node.total_ram
            const free = node.total_vram > 0 ? node.available_vram : node.available_ram
            const used = Math.max(0, total - (free || 0))
            return <Meter key={node.id || name} name={name} label={t('capacity.nodeMeter', { name, used: gbLabel(used), total: gbLabel(total) })} used={used} total={total} />
          })}
        </ul>
      )}
    </>
  )
}

// GPU and system memory, each only when the server reads it.
function MachineBody({ t, resources }) {
  const gpus = Array.isArray(resources?.gpus) ? resources.gpus : []
  const sum = key => gpus.reduce((acc, gpu) => acc + (Number(gpu?.[key]) || 0), 0)
  const pools = [
    { key: 'gpu', used: sum('used_vram'), total: sum('total_vram') },
    { key: 'ram', used: resources?.ram?.used || 0, total: resources?.ram?.total || 0 },
  ].filter(pool => pool.total > 0)
  if (pools.length === 0) return <p className="ov-empty">{t('overview.machineFailed')}</p>
  return (
    <ul className="ov-meters">
      {pools.map(({ key, used, total }) => (
        <Meter
          key={key} name={t(`overview.${key}`)} used={used} total={total} tone={used / total >= MEMORY_WARN ? 'warn' : undefined}
          label={t('capacity.nodeMeter', { name: t(`overview.${key}`), used: gbLabel(used), total: gbLabel(total) })} note={`${gbLabel(used)} / ${gbLabel(total)}`}
        />
      ))}
    </ul>
  )
}

function DiskLine({ t, disk }) {
  if (!(disk?.total > 0)) return null
  return (
    <p className="ov-foot">
      <StatusChip tone="ok">{t('overview.disk')}</StatusChip>
      <span>{t('overview.diskFree', { free: gbLabel(disk.available), total: gbLabel(disk.total) })}</span>
    </p>
  )
}

function TrafficBody({ t, traces }) {
  if (!traces || !traces.total) return <p className="ov-empty">{t('failures.none')}</p>
  const buckets = Array.isArray(traces.buckets) ? traces.buckets : []
  const peak = buckets.reduce((m, b) => Math.max(m, b.count || 0), 0)
  const rate = traces.total > 0 ? (traces.errors / traces.total) * 100 : 0
  return (
    <>
      <dl className="ov-stats" data-testid="operate-traffic">
        <Stat label={t('overview.requests')} value={traces.total.toLocaleString()} />
        <Stat label={t('overview.failed')} value={`${rate.toFixed(rate >= 10 ? 0 : 1)}%`} tone={traces.errors > 0 ? 'warn' : undefined} />
        <Stat label={t('overview.p95')} value={(traces.p95_ms ?? 0).toLocaleString()} unit="ms" />
      </dl>
      {peak > 0 && (
        <div className="ov-bars" role="img" aria-label={t('overview.barsLabel', { hours: traces.window_hours || 24 })}>
          {buckets.map(b => (
            <span key={b.start} className="ov-bars__bar" data-error={b.errors > 0 ? 'true' : undefined} style={cssVars({ '--ov-h': `${Math.max(4, ((b.count || 0) / peak) * 100).toFixed(0)}%` })} />
          ))}
        </div>
      )}
    </>
  )
}

// The last changes, one line each. The History tab has the rest.
function RecentBody({ runs, records, operations, userNames, failed, t, tc }) {
  const words = useTimeWords()
  const days = useMemo(() => groupByDay(historyEntries({ runs, records, operations, userNames })), [runs, records, operations, userNames])
  const rows = days.flatMap(({ day, ago, entries }) => entries.map(entry => ({ entry, when: words.short({ day, ago, at: entry.at }) }))).slice(0, ROWS_SHOWN)
  if (rows.length === 0) return failed ? null : <p className="ov-empty" data-testid="overview-recent-none">{t('overview.recentNone')}</p>
  return (
    <ul className="ov-recent">
      {rows.map(({ entry, when }) => {
        const look = OUTCOME_LOOK[worstOutcome(entry.items)]
        const many = entry.items.length > 1
        return (
          <li key={entry.id} data-testid="overview-recent-item">
            <Icon name={look.icon} className="ov-recent__icon" data-tone={look.tone} aria-hidden="true" />
            <span className="ov-recent__what">
              {entryTitle(entry, tc)}
              {many && <small>{names(t, entry.items.map(i => i.name))}: {countWords(countOutcomes(entry.items), tc)}</small>}
            </span>
            <Who who={entry.who} />
            <time dateTime={entry.at}>{when}</time>
          </li>
        )
      })}
    </ul>
  )
}
