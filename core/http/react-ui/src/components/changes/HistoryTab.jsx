/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Button, Callout, EmptyState, LoadError, PageLoading, Segmented } from '../ui'
import Icon from '../Icon'
import OperationCard from '../OperationCard'
import EntryRow from './EntryRow'
import KeptVersions from './KeptVersions'
import RollBackDialog from './RollBackDialog'
import { countWords, useTimeWords } from './words'
import { useOperationActions, isRetryable } from '../../hooks/useOperationActions'
import { useRecordRetry } from '../../hooks/useRecordRetry'
import { usePreviousVersions } from '../../hooks/usePreviousVersions'
import { isAddonInstallOp } from '../../utils/addonQueue'
import { updateRunsApi } from '../../utils/api'
import { filterEntries, groupByDay, HISTORY_KINDS, HISTORY_WHO, opKind, summaryOf } from '../../utils/changes'

// What changed on this server, by day: update runs with their items, and
// single installs and removals. A failed operation that nobody answered yet
// has no end time, so it stays above the days with its actions.
//
//   failing   the failed operations that wait for a person
//   filters   { kind, who, problems } and setFilter(name, value)
//   runId     the run the address names
//   onStarted(id)  work started again: show it running (id '' for a single one)
export default function HistoryTab({ history, failing, filters, setFilter, runId, runActive, addToast, onStarted }) {
  const { t } = useTranslation('changes')
  const { t: to } = useTranslation('operate')
  const navigate = useNavigate()
  const words = useTimeWords()
  const actions = useOperationActions(addToast)
  const retryRecord = useRecordRetry(addToast)
  const [pending, setPending] = useState('')
  const [rollingBack, setRollingBack] = useState(null)
  const { entries, loaded, runsError, recordsError, retention, refresh } = history
  const { kind, who, problems } = filters
  const previous = usePreviousVersions(`${entries[0]?.id || ''}:${entries.length}`)

  const days = useMemo(() => groupByDay(filterEntries(entries, { kind, who, problems })), [entries, kind, who, problems])
  // A failed operation that waits does not say who started it, so a "who" filter
  // leaves it out.
  const waiting = failing.filter(op => who === 'anyone' && (kind === 'all' || opKind(op) === kind))
  const summary = summaryOf(entries)
  const unknown = entries.some(e => !e.who)
  const filtered = kind !== 'all' || who !== 'anyone' || problems

  const onRetry = useCallback(async (entry) => {
    setPending(entry.id)
    try {
      if (entry.type === 'run') {
        const next = await updateRunsApi.retry(entry.runId)
        onStarted(next?.id || '')
      } else if (await retryRecord(entry.items[0].source)) onStarted('')
    } catch (err) {
      addToast?.(to('activity.retryFailed', { message: err.body?.message || err.message }), 'error')
    } finally {
      setPending('')
    }
  }, [retryRecord, onStarted, addToast, to])
  // An add-on install is reviewed again on the Add-ons page, where its host
  // access is shown; the link opens that review.
  const reviewAddon = useCallback((op) => navigate(`/app/addons?review=${encodeURIComponent(op.name)}`), [navigate])

  if (!loaded) return <PageLoading label={t('tabs.history')} testId="history-loading" />
  if (runsError && recordsError) return <LoadError title={t('history.error')} error={{ message: runsError }} onRetry={refresh} testId="history-error" />

  // The limits are settings of the server; without its change log, the single
  // changes are only in its memory.
  const limits = recordsError ? [] : retention ? [
    retention.days > 0 && t('history.limitDays', { count: retention.days }),
    retention.keep > 0 && t('history.limitKeep', { count: retention.keep }),
    unknown && t('history.limitUnknown'),
  ].filter(Boolean) : [t('history.limitMemory')]
  const clear = () => setFilter({ kind: '', who: '', problems: '' })
  return (
    <div data-testid="changes-history">
      <div className="cg-summary">
        <p data-testid="history-summary"><strong>{t('history.week')}</strong> {[t('history.total', { count: summary.total }), countWords(summary, t)].filter(Boolean).join(', ')}.</p>
        <Button size="sm" variant={problems ? 'secondary' : 'ghost'} icon="filter" aria-pressed={problems} onClick={() => setFilter({ problems: problems ? '' : '1' })} data-testid="history-problems">{t('history.onlyProblems')}</Button>
      </div>
      <div className="cg-filters">
        <Segmented
          options={HISTORY_KINDS.map(id => ({ id, label: t(id === 'all' ? 'kind.all' : `section.${id}`) }))}
          value={kind} onChange={id => setFilter({ kind: id === 'all' ? '' : id })} label={t('history.kindLabel')} testId="history-kind" itemTestId="history-kind-"
        />
        <Segmented
          options={HISTORY_WHO.map(id => ({ id, label: t(`who.${id}`) }))}
          value={who} onChange={id => setFilter({ who: id === 'anyone' ? '' : id })} label={t('history.whoLabel')} testId="history-who" itemTestId="history-who-"
        />
      </div>
      {who !== 'anyone' && unknown && <p className="cg-line">{t('history.whoNote')}</p>}
      {(runsError || recordsError) && (
        <LoadError title={runsError ? t('history.missingRuns') : t('history.missingRecords')} error={{ message: runsError || recordsError }} nothingChanged={false} onRetry={refresh} testId="history-partial" />
      )}
      {runId && !runsError && !history.runs.some(run => run.id === runId) && <Callout tone="info" testId="history-run-gone">{t('history.runGone')}</Callout>}

      {waiting.length > 0 && (
        <section className="cg-day" aria-labelledby="cg-waiting" data-testid="history-waiting">
          <h2 className="cg-day__title" id="cg-waiting">{to('status.rows.needs')} <span>{waiting.length}</span></h2>
          <ul className="uc-list cg-list">
            {waiting.map(op => (
              <li key={op.jobID || op.id} className="cg-op">
                <OperationCard operation={op} onDismiss={actions.dismiss} onRetry={isRetryable(op) ? actions.retry : undefined} onReview={isAddonInstallOp(op) ? reviewAddon : undefined} />
              </li>
            ))}
          </ul>
        </section>
      )}
      {days.map((group) => {
        const { name, date } = words.day(group)
        const id = `cg-day-${group.day}`
        return (
          <section key={group.day} className="cg-day" aria-labelledby={id} data-testid="history-day">
            <h2 className="cg-day__title" id={id}>{name || date} {name && <span>{date}</span>}</h2>
            <ul className="uc-list cg-list">
              {group.entries.map(entry => (
                <EntryRow key={entry.id} entry={entry} named={Boolean(runId) && entry.runId === runId} pending={pending === entry.id} locked={runActive} onRetry={onRetry} rollbacks={previous.byChange} onRollBack={setRollingBack} />
              ))}
            </ul>
          </section>
        )
      })}
      {days.length === 0 && waiting.length === 0 && (filtered
        ? <EmptyState variant="no-results" icon="filter" title={t('history.none')} actions={<Button onClick={clear}>{t('history.clear')}</Button>} testId="history-none" />
        : !(runsError || recordsError) && <EmptyState variant="first-run" icon="history" title={t('history.emptyTitle')} body={t('history.emptyBody')} actions={<Button to="/app/models">{to('activity.browseModels')}</Button>} testId="history-empty" />)}
      {limits.length > 0 && <p className="cg-note" data-testid="history-limits">
        <Icon name="info" aria-hidden="true" />
        <span>{limits.join(' ')}</span>
      </p>}
      <KeptVersions previous={previous} onRollBack={setRollingBack} runActive={runActive} addToast={addToast} />
      {rollingBack && (
        <RollBackDialog
          kept={rollingBack} onClose={() => setRollingBack(null)} onFailed={previous.refresh}
          onStarted={() => { addToast?.(t('rollback.started', { name: rollingBack.name }), 'info'); setRollingBack(null) }}
        />
      )}
    </div>
  )
}
