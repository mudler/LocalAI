/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Button, Callout, EmptyState, LoadError, PageLoading, TabPanel, Tabs } from '../components/ui'
import AdminPage from '../components/admin/AdminPage'
import Icon from '../components/Icon'
import AvailableTab from '../components/changes/AvailableTab'
import HistoryTab from '../components/changes/HistoryTab'
import RunningList from '../components/changes/RunningList'
import CancelUndo from '../components/changes/CancelUndo'
import { useRunning } from '../components/changes/useRunning'
import { upgradeFailureWords } from '../components/addons/updateReview'
import { useOperateSummary } from '../contexts/OperateSummaryContext'
import { useOperations } from '../hooks/useOperations'
import { useUpdates } from '../contexts/UpdatesContext'
import { useActivityFeed } from '../hooks/useActivityFeed'
import { useChangeHistory } from '../hooks/useChangeHistory'
import { useUpgradeRun } from '../hooks/useUpgradeRun'
import { attentionOf, countsOf, runKeys as keysOf } from '../utils/upgradeRun'
import { HISTORY_KINDS, HISTORY_WHO, inRun, outsideRun, runJobs, tabOf } from '../utils/changes'
import { isPending } from '../utils/updates'
import '../components/updates/updates.css'
import '../components/changes/changes.css'

const NO_NAMES = new Map()
const oneOf = (value, list) => (list.includes(value) ? value : list[0])

// Changes: what can be updated, what runs now and what changed, as three tabs
// of one page. The address says which tab, filter and run is shown:
//
//   ?tab=available&filter=ready|needs-you|current
//   ?tab=running
//   ?tab=history&run=<id>&kind=backend|model|addon&who=person|auto&problems=1
//   ?run=<id>   the run where it is: Running while it runs, else History
export default function Changes() {
  const { t } = useTranslation('changes')
  const { t: tu } = useTranslation('updates')
  const updates = useUpdates()
  if (!updates || !updates.enabled) {
    return (
      <AdminPage className="cg-page" title={t('title')} supporting={t('supporting')} data-testid="changes-page">
        <EmptyState variant="unavailable" title={tu('adminOnly.title')} body={tu('adminOnly.body')} />
      </AdminPage>
    )
  }
  return <ChangesPage updates={updates} />
}

function ChangesPage({ updates }) {
  const { t } = useTranslation('changes')
  const { t: tu } = useTranslation('updates')
  const { t: ta } = useTranslation('addons')
  const addToast = useOutletContext()?.addToast
  const summary = useOperateSummary()
  const userNames = summary?.userNames || NO_NAMES
  const [params, setParams] = useSearchParams()
  const { error: operationsError, refetch: refetchOperations } = useOperations()
  const feed = useActivityFeed()
  const history = useChangeHistory({ feed, userNames })
  const { refresh: refreshHistory } = history
  // The run this page watched to its end, told until the next one starts.
  const [ended, setEnded] = useState(null)
  // The run is the server's. When it ends the lists change: read them again.
  const upgrade = useUpgradeRun({
    installed: updates.addons.installed,
    onEnded: (run) => { setEnded(run); updates.refresh(); refreshHistory() },
  })
  useEffect(() => { if (upgrade.running) setEnded(null) }, [upgrade.running])
  const running = useRunning({ upgrade, feed, rows: updates.rows, userNames })
  const activeKeys = useMemo(() => keysOf(running.list.run), [running.list.run])

  const change = useCallback((patch, options = { replace: true }) => {
    setParams((prev) => {
      const out = new URLSearchParams(prev)
      for (const [key, value] of Object.entries(patch)) {
        if (value) out.set(key, value)
        else out.delete(key)
      }
      return out
    }, options)
  }, [setParams])

  // An address that names only a run opens the run where it is, which is known
  // once the runs were read. The tab is then written into the address, so a run
  // that ends does not move the page away from the person who watches it.
  const runId = params.get('run') || ''
  const undecided = Boolean(runId) && !params.get('tab')
  const known = upgrade.loaded && history.runsLoaded
  const named = runId ? (upgrade.run?.id === runId ? upgrade.run : history.runs.find(run => run.id === runId)) || null : null
  const tab = tabOf(params, named)
  useEffect(() => { if (undecided && known) change({ tab }) }, [undecided, known, tab, change])

  // Leaving a tab leaves what only it reads: a filter of the updates means
  // nothing to the history.
  const setTab = (next) => change({ tab: next, filter: '', run: '', kind: '', who: '', problems: '' }, { replace: false })
  const showRunning = useCallback((id) => { change({ tab: 'running', filter: '', kind: '', who: '', problems: '', run: id }, { replace: false }); upgrade.refresh() }, [change, upgrade])

  const available = updates.rows.filter(r => isPending(r) && r.state !== 'updating' && !activeKeys.has(r.id)).length
  // A failed item of a run is told by its run, not once more as an operation.
  const failing = useMemo(() => {
    const jobs = runJobs(history.runs)
    return outsideRun(feed.operations.filter(op => op.error && !inRun(op, jobs)), running.list.run)
  }, [feed.operations, history.runs, running.list.run])

  const items = [
    { id: 'available', label: t('tabs.available'), count: available || null },
    { id: 'running', label: t('tabs.running'), count: running.count || null, countTone: 'accent' },
    { id: 'history', label: t('tabs.history'), count: failing.length || null, countTone: 'error' },
  ]
  const runError = upgrade.errorCode ? upgradeFailureWords(upgrade.errorCode, ta, upgrade.error, 'run') : upgrade.error

  return (
    <AdminPage className="cg-page" title={t('title')} supporting={t('supporting')} data-testid="changes-page" data-tab={undecided && !known ? undefined : tab}>
      <Tabs items={items} value={tab} onChange={setTab} idPrefix="changes" label={t('tabs.label')} testId="changes-tabs" itemTestId="changes-tab-" />
      <TabPanel idPrefix="changes" value={tab} className="cg-panel">
        {undecided && !known ? <PageLoading label={t('title')} /> : (
          <>
            {tab === 'available' && (
              <AvailableTab
                updates={updates} upgrade={upgrade} runKeys={activeKeys} addToast={addToast} onFollow={showRunning}
                filter={params.get('filter')} setFilter={id => change({ filter: id === 'all' ? '' : id })}
              />
            )}
            {tab === 'running' && (
              <>
                {ended && <EndedCallout run={ended} onOpen={() => change({ tab: 'history', run: ended.id }, { replace: false })} />}
                {runError && <Callout tone="error" role="alert" testId="changes-run-error">{tu('run.actionFailed', { message: runError })}</Callout>}
                {operationsError && <LoadError title={t('running.error')} error={{ message: operationsError }} nothingChanged={false} onRetry={refetchOperations} testId="running-error" />}
                {running.count > 0 ? (
                  <>
                    <RunningList {...running.list} startOpen />
                    <p className="cg-note"><Icon name="info" aria-hidden="true" /><span>{t('running.note')}</span></p>
                  </>
                ) : !operationsError && (
                  <EmptyState
                    icon="check-circle" title={t('running.emptyTitle')} body={t('running.emptyBody')} testId="running-empty"
                    actions={<Button onClick={() => setTab('available')}>{t('running.seeAvailable')}</Button>}
                  />
                )}
              </>
            )}
            {tab === 'history' && (
              <HistoryTab
                history={history} failing={failing} runId={runId} runActive={upgrade.running} singleServer={summary?.distributed === false}
                filters={{ kind: oneOf(params.get('kind'), HISTORY_KINDS), who: oneOf(params.get('who'), HISTORY_WHO), problems: params.get('problems') === '1' }}
                setFilter={change} addToast={addToast} onStarted={showRunning}
              />
            )}
          </>
        )}
      </TabPanel>
      <CancelUndo undo={running.undo} />
    </AdminPage>
  )
}

// The result of the run that ended while the page showed it.
function EndedCallout({ run, onOpen }) {
  const { t } = useTranslation('changes')
  const { t: tu } = useTranslation('updates')
  const { updated } = countsOf(run)
  const attention = attentionOf(run)
  const text = attention > 0 ? tu('run.result.attention', { updated, count: attention })
    : run.state === 'cancelled' ? tu('run.result.cancelled', { count: updated })
      : tu('run.result.done', { count: updated })
  return (
    <Callout tone={attention > 0 ? 'warn' : 'ok'} role="status" title={t('ended')} testId="changes-run-ended" actions={<Button size="sm" onClick={onOpen}>{t('seeHistory')}</Button>}>
      {text}
    </Callout>
  )
}
