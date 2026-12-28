/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Callout, EmptyState, LoadError, PageLoading, Segmented, Switch } from '../ui'
import Icon from '../Icon'
import UpdateRow from '../updates/UpdateRow'
import UpdateStrip, { UpdateSources } from '../updates/UpdateStrip'
import ReviewDialog from '../updates/ReviewDialog'
import ModelAdoptBulk from '../updates/ModelAdoptBulk'
import { ModelActionDialogs } from '../updates/ModelUpgradeDialog'
import ApproveUpgradeDialog from '../addons/ApproveUpgradeDialog'
import { upgradeFailureWords } from '../addons/updateReview'
import { useModelUpgradeActions } from '../../hooks/useModelUpgradeActions'
import { useUpdateActions } from '../../hooks/useUpdateActions'
import { CHECK_COOLDOWN_MS } from '../../contexts/UpdatesContext'
import { backendsApi, previousVersionsApi } from '../../utils/api'
import {
  breakdownOf, currentBackendRows, filterCounts, filterRows, groupRows, headlineOf, isPending, normalizeFilter,
} from '../../utils/updates'
import { canAdopt } from '../../utils/modelUpdates'

const NARROW = '(max-width: 639px)'
const FILTERS = ['all', 'ready', 'needs-you', 'current']
const SECTIONS = [
  { id: 'backend', kinds: ['gallery', 'library'] },
  { id: 'model', kinds: ['model'] },
  { id: 'addon', kinds: ['addon'] },
]

function useNarrow() {
  const read = () => (typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia(NARROW).matches : false)
  const [narrow, setNarrow] = useState(read)
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return undefined
    const mq = window.matchMedia(NARROW)
    const onChange = () => setNarrow(mq.matches)
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])
  return narrow
}

// What can be updated: backends, models and add-ons, each kind with its own
// automatic switch, and the freshness of every source. The data is the
// shell-level UpdatesProvider's; this tab adds the installed backends (for the
// "up to date" line), the filter and the actions. What is being updated now is
// in the Running tab.
//
//   upgrade      the update run (useUpgradeRun of the page)
//   runKeys      the keys of the items of the run that runs now
//   onFollow(id) shows a run: the one just started, or one started elsewhere
export default function AvailableTab({ updates, upgrade, runKeys, filter: asked, setFilter, addToast, onFollow }) {
  const { t } = useTranslation('updates')
  const { t: tc } = useTranslation('changes')
  const { t: ta } = useTranslation('addons')
  const filter = normalizeFilter(asked) === 'updating' ? 'all' : normalizeFilter(asked)
  const [installedBackends, setInstalledBackends] = useState(null)
  const [now, setNow] = useState(Date.now())
  const narrow = useNarrow()
  const actions = useUpdateActions({ updates })
  // A model row's Upgrade or Retry may start a run of one on the server: look
  // for it at once.
  const model = useModelUpgradeActions({ readModels: updates.readModels, addToast, onStarted: upgrade.refresh })
  const runActive = upgrade.running

  // The installed backends, for the ones that are known to be current. Read
  // again when a check answers.
  const checkedAt = updates.snapshot ? updates.snapshot.checkedAt : ''
  useEffect(() => {
    let alive = true
    backendsApi.listInstalled()
      .then((list) => { if (alive) setInstalledBackends(Array.isArray(list) ? list : (list && Array.isArray(list.backends) ? list.backends : [])) })
      .catch(() => { if (alive) setInstalledBackends([]) })
    return () => { alive = false }
  }, [checkedAt])

  // The button is disabled for a short time after a check, as the server
  // answers a check within that time from the last one.
  const lastCheckAt = updates.lastCheck ? updates.lastCheck.at : 0
  useEffect(() => {
    if (!lastCheckAt) return undefined
    const left = CHECK_COOLDOWN_MS - (Date.now() - lastCheckAt)
    setNow(Date.now())
    if (left <= 0) return undefined
    const timer = setTimeout(() => setNow(Date.now()), left + 50)
    return () => clearTimeout(timer)
  }, [lastCheckAt])
  const cooling = Boolean(lastCheckAt) && now - lastCheckAt < CHECK_COOLDOWN_MS

  const allRows = useMemo(
    () => [...updates.rows, ...currentBackendRows(installedBackends || [], updates.snapshot)],
    [updates.rows, installedBackends, updates.snapshot],
  )
  const rowsByKey = useMemo(() => new Map(allRows.map(r => [r.id, r])), [allRows])
  // What is being updated is listed once, in the Running tab.
  const rows = useMemo(() => allRows.filter(r => r.state !== 'updating' && !runKeys.has(r.id)), [allRows, runKeys])
  const updating = allRows.filter(r => r.state === 'updating' && !runKeys.has(r.id))
  const counts = useMemo(() => filterCounts(rows), [rows])
  const headline = headlineOf({ rows: allRows, sources: updates.sources, loading: updates.loading, loadError: updates.loadError })

  // Every update starts from a review: "Update N ready" reviews every ready
  // row (models included, unselected by default), a row's Update or Retry
  // reviews that row alone. A backend that nodes report is in the same review:
  // the server names the models that stop. A backend that a roll back holds is
  // updated only from its own row. Per-node control stays on the
  // row's Nodes page.
  const readyRows = useMemo(() => rows.filter(r => r.state === 'ready' && !r.onHold), [rows])
  const readyCount = readyRows.filter(r => r.startable && r.kind !== 'model').length
  const { openReview } = upgrade
  const onUpdate = useCallback((row) => { openReview([row], { single: true }) }, [openReview])
  const { setReview } = actions
  const onRetry = useCallback((row) => {
    // The approval of a held upgrade is spent when it is accepted: a new try is a new review.
    if (row.approval && row.grant) setReview(row.grant)
    else openReview([row], { single: true })
  }, [setReview, openReview])
  const onStart = async () => {
    const started = await upgrade.start()
    if (started && started.id) onFollow(started.id)
  }

  // One line under the sentence: a failed action on the run, else the result
  // of the last model action, else the answer of the last check. It is the one
  // live region of the tab.
  let result = ''
  if (upgrade.error || upgrade.errorCode) result = t('run.actionFailed', { message: upgrade.errorCode ? upgradeFailureWords(upgrade.errorCode, ta, upgrade.error, 'run') : upgrade.error })
  else if (model.announcement) result = model.announcement
  else if (updates.lastCheck && !updates.checking) {
    const failed = updates.sources.filter(s => s.state === 'failed').length
    result = [
      t('check.result', { count: allRows.filter(isPending).length }),
      failed > 0 ? t('check.failedSources', { count: failed }) : '',
      updates.lastCheck.throttled ? t('check.throttled') : '',
    ].filter(Boolean).join(' ')
  }

  // A server that keeps no update runs: nothing can start from this page.
  const noRuns = upgrade.unavailable
  const lockedReason = runActive ? t('run.busy') : noRuns ? t('run.unavailable') : ''
  const primary = readyRows.length > 0 ? (
    <span className="uc-primary">
      <Button
        variant="primary" icon="arrow-up" disabled={upgrade.review != null || noRuns || runActive} title={lockedReason || undefined}
        onClick={() => openReview(readyRows)} data-testid="updates-update-ready"
      >
        {readyCount > 0 ? t('bulk.start', { count: readyCount }) : t('bulk.review')}
      </Button>
    </span>
  ) : null

  // Ends the hold a roll back put on a backend: automatic updates take it again.
  const onRelease = async (row) => {
    try {
      await previousVersionsApi.releaseBackendHold(row.name)
    } catch (err) {
      addToast?.(t('row.releaseFailed', { message: err.body?.error || err.message }), 'error')
    }
    updates.readBackend()
  }

  const renderRow = (row) => (
    <UpdateRow
      key={row.id} row={row} onUpdate={onUpdate} onRetry={onRetry} onReview={(r) => setReview(r.grant)}
      onCancel={actions.cancel} onCheck={actions.check} onRelease={onRelease} checking={actions.checking(row)}
      locked={runActive || noRuns} lockedReason={lockedReason} model={model.actions}
    />
  )

  const body = () => {
    if (updates.loading) return <PageLoading label={t('loading')} testId="updates-loading" />
    if (updates.loadError) {
      return <LoadError title={t('loadError.title')} error={updates.backend.error} testId="updates-load-error" onRetry={() => updates.refresh()} />
    }
    const dismissed = updates.dismissed || []
    const nothingInstalled = installedBackends != null && installedBackends.length === 0 && updates.addons.installed.length === 0 && allRows.length === 0 && dismissed.length === 0
    if (nothingInstalled && updates.sources.every(s => s.state !== 'failed')) {
      return (
        <EmptyState
          title={t('empty.title')}
          body={t('empty.body')}
          actions={(
            <>
              <Button to="/app/backends">{t('empty.backends')}</Button>
              <Button to="/app/addons">{t('empty.addons')}</Button>
            </>
          )}
        />
      )
    }
    const options = FILTERS.map(id => ({ id, label: t(`filter.${id}`), count: counts[id] }))
    return (
      <>
        {rows.length > 0 && (
          <Segmented options={options} value={filter} onChange={setFilter} label={t('filter.label')} testId="updates-filter" itemTestId="updates-filter-" />
        )}
        {rows.length > 0 && filterRows(rows, filter).length === 0 && <p className="uc-none" data-testid="updates-filter-empty">{t('filter.none')}</p>}
        {SECTIONS.map(({ id, kinds }) => (
          <KindSection
            key={id} id={id} rows={filterRows(rows, filter).filter(r => kinds.includes(r.kind))} filter={filter} renderRow={renderRow}
            auto={<AutoLine kind={id} updates={updates} addToast={addToast} />}
          >
            {id === 'model' && filter === 'all' && (rows.some(canAdopt) || model.summary || dismissed.length > 0) && <ModelAdoptBulk model={model} rows={rows} dismissed={dismissed} renderRow={renderRow} />}
          </KindSection>
        ))}
      </>
    )
  }

  return (
    <div data-testid="updates-page" data-narrow={narrow || undefined}>
      <UpdateStrip
        headline={headline} breakdown={breakdownOf(allRows)} lastChecked={checkedAt} checking={updates.checking} cooling={cooling}
        result={result} onCheck={updates.checkNow} primary={narrow ? null : primary}
      />
      {!updates.loading && !updates.loadError && (
        <UpdateSources
          sources={updates.sources} onCheck={updates.checkNow} checking={updates.checking}
          installsDisabled={Boolean(updates.snapshot && updates.snapshot.installsDisabled)}
        />
      )}
      {runActive && (
        <p className="cg-line" data-testid="changes-run-active">
          <Icon name="clock" aria-hidden="true" />
          {tc('available.runActive', { count: runKeys.size })}
          <Button size="sm" variant="ghost" onClick={() => onFollow(upgrade.run.id)}>{tc('available.seeRun')}</Button>
        </p>
      )}
      {updating.length > 0 && (
        <p className="cg-line" data-testid="changes-updating">
          <Icon name="clock" aria-hidden="true" />
          {tc('available.updating', { names: updating.map(r => r.name).join(', ') })}
          <Button size="sm" variant="ghost" onClick={() => onFollow('')}>{tc('available.seeRun')}</Button>
        </p>
      )}
      {noRuns && <Callout tone="warn" testId="updates-runs-unavailable">{t('run.unavailable')}</Callout>}
      {body()}
      {narrow && primary && <div className="uc-sticky" data-testid="updates-sticky">{primary}</div>}
      {actions.review && (
        <ApproveUpgradeDialog
          addon={actions.review}
          upgrade={actions.addonUpgrade}
          onClose={() => setReview(null)}
          onDone={(done) => { setReview(cur => (cur && cur.id === done.id ? null : cur)); updates.readAddons(); upgrade.refresh() }}
        />
      )}
      <ReviewDialog
        review={upgrade.review} rowsByKey={rowsByKey} busy={upgrade.busy} onToggle={upgrade.toggle}
        onSelectAll={upgrade.selectAll} onSelectNone={upgrade.selectNone} onStart={onStart}
        onFollow={(id) => { upgrade.closeReview(); onFollow(id) }} onClose={upgrade.closeReview}
      />
      <ModelActionDialogs model={model} />
    </div>
  )
}

// One kind: its heading with the automatic switch, what is out of date (what
// needs a person first), and one closed line for the ones that are current.
function KindSection({ id, rows, filter, renderRow, auto, children }) {
  const { t } = useTranslation('updates')
  const { t: tc } = useTranslation('changes')
  const [showCurrent, setShowCurrent] = useState(false)
  const groups = groupRows(rows)
  const listed = [...groups.needs, ...groups.ready, ...groups.other]
  const { current } = groups
  if (rows.length === 0 && (filter !== 'all' || !children)) return null
  const open = showCurrent || filter === 'current'
  const heading = `cg-kind-${id}`
  return (
    <section className="cg-kind" aria-labelledby={heading} data-section={id}>
      <div className="cg-kind__head">
        <h2 className="uc-group__title" id={heading}>{tc(`section.${id}`)} {listed.length > 0 && <span className="uc-group__count">{listed.length}</span>}</h2>
        {auto}
      </div>
      {listed.length > 0 && <ul className="uc-list">{listed.map(renderRow)}</ul>}
      {current.length > 0 && (
        <div className="uc-current" data-group="current">
          <div className="uc-current__line">
            <Icon name="check" aria-hidden="true" />
            <p className="uc-current__text">
              <strong>{t('group.current', { count: current.length })}</strong>
              {!open && <span className="uc-current__names">: {current.slice(0, 4).map(r => r.name).join(', ')}{current.length > 4 ? '…' : ''}</span>}
            </p>
            {filter !== 'current' && (
              <Button size="sm" variant="ghost" aria-expanded={open} onClick={() => setShowCurrent(v => !v)} data-testid="updates-current-toggle">
                {open ? t('group.hide') : t('group.show')}
              </Button>
            )}
          </div>
          {open && <ul className="uc-list">{current.map(renderRow)}</ul>}
        </div>
      )}
      {children}
    </section>
  )
}

// Whether a kind installs its new versions by itself. A switch only where the
// server can keep it: a deployment that sets the value, a server whose installs
// are off and an owner that did not answer give no switch.
function AutoLine({ kind, updates, addToast }) {
  const { t } = useTranslation('changes')
  const [saving, setSaving] = useState(false)
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  const labelId = useId()
  if (kind === 'model') return <span className="cg-auto" data-testid="auto-model">{t('auto.model')}</span>
  const { snapshot, autoUpdate, addons } = updates
  const backend = kind === 'backend'
  const known = backend ? Boolean(snapshot?.autoUpdate) && !snapshot.installsDisabled : addons.on && addons.autoKnown
  if (!known) return null
  const on = backend ? autoUpdate.backends : autoUpdate.addons
  const text = t(`auto.${kind}${on ? 'On' : 'Off'}`)
  if (backend && snapshot.autoUpdate.locked) {
    return <span className="cg-auto" data-testid="auto-backend">{text} ({t('auto.locked')})</span>
  }
  const save = async (next) => {
    setSaving(true)
    try {
      await (backend ? updates.setAutoBackends : updates.setAutoAddons)(next)
    } catch (err) {
      addToast?.(t('auto.failed', { message: err.message }), 'error')
    } finally {
      if (alive.current) setSaving(false)
    }
  }
  return (
    <span className="cg-auto" data-testid={`auto-${kind}`}>
      <span id={labelId}>{text}</span>
      <Switch checked={on} disabled={saving} onChange={save} labelledBy={labelId} testId={`auto-${kind}-switch`} />
    </span>
  )
}
