/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { chatTriggersApi, workflowsApi } from '../../../utils/api'
import { jobOfRun, waitSentence } from '../../../utils/agentJobs'
import { runOrder } from '../../../utils/automationGraph'
import { kindOf } from '../nodes/registry'
import { formatWhen } from '../../agents/AgentBits'
import Icon from '../../Icon'
import { Button, Callout, EmptyState, LoadError, StatusChip, Tabs } from '../../ui'
import GraphCanvas from './GraphCanvas'
import { RUN_TONE, stepStates, stepTitle } from './bits'

const DONE = new Set(['done', 'failed', 'skipped', 'stopped'])

function Chip({ status }) {
  const { t } = useTranslation('agents')
  return <StatusChip tone={RUN_TONE[status] || 'idle'} label={t(`automations.runs.status.${status}`, { defaultValue: status })} />
}

function Json({ value, label }) {
  if (value == null) return null
  return <pre className="au-code au-json" tabIndex={0} aria-label={label}>{JSON.stringify(value, null, 2)}</pre>
}

// The runs of a workflow: the list on the left, the run lit on its graph or
// as a table, and the detail of one step. A run that goes on follows its
// server-sent events: each event reloads the run.
export function WorkflowRuns({ workflow, doc, ctx, runId, onRun, onRunAgain, addToast }) {
  const { t } = useTranslation('agents')
  const [runs, setRuns] = useState(null)
  const [error, setError] = useState(null)
  const [detail, setDetail] = useState(null)
  const [view, setView] = useState('graph')
  const [picked, setPicked] = useState('')
  const [stopping, setStopping] = useState(false)
  const timer = useRef(null)

  const loadRuns = useCallback(() => workflowsApi.runs(workflow.id).then((r) => { setRuns(r.runs || []); setError(null) }).catch(setError), [workflow.id])
  const loadRun = useCallback((rid) => workflowsApi.getRun(rid).then(setDetail).catch(() => {}), [])
  useEffect(() => { loadRuns() }, [loadRuns])
  useEffect(() => {
    if (!runId && runs?.length) onRun(runs[0].id)
  }, [runId, runs, onRun])
  useEffect(() => {
    setDetail(null)
    if (runId) loadRun(runId)
  }, [runId, loadRun])

  const status = detail?.run?.status
  useEffect(() => {
    if (!runId || !status || DONE.has(status) || typeof EventSource === 'undefined') return undefined
    const es = new EventSource(workflowsApi.eventsUrl(runId), { withCredentials: true })
    const reload = () => {
      clearTimeout(timer.current)
      timer.current = setTimeout(() => { loadRun(runId); loadRuns() }, 150)
    }
    es.addEventListener('event', reload)
    es.onerror = () => { if (es.readyState === EventSource.CLOSED) reload() }
    return () => { es.close(); clearTimeout(timer.current) }
  }, [runId, status, loadRun, loadRuns])

  const { states, records } = useMemo(() => stepStates(detail?.steps), [detail])
  const ordered = useMemo(() => runOrder(doc).filter((s) => !kindOf(s.kind).local), [doc])
  const rec = picked ? records[picked] : null
  const pickedStep = doc.steps.find((s) => s.id === picked)

  const stop = () => {
    setStopping(true)
    workflowsApi.stopRun(runId).then(() => loadRun(runId))
      .catch((e) => addToast(t('jobs.actionFailed', { message: e.message }), 'error'))
      .finally(() => setStopping(false))
  }

  if (error) return <LoadError title={t('automations.runs.failed')} error={error} onRetry={loadRuns} />
  if (runs && runs.length === 0) {
    return <EmptyState icon="history" title={t('automations.runs.noneTitle')} body={t('automations.runs.none')} testId="au-runs-empty" />
  }
  return (
    <div className="au-runs" data-testid="au-runs">
      <nav className="au-runs__list" aria-label={t('automations.runs.list')}>
        <ul>
          {(runs || []).map((r) => (
            <li key={r.id}>
              <button type="button" className="au-runs__item" aria-current={r.id === runId || undefined} onClick={() => { setPicked(''); onRun(r.id) }} data-testid="au-run-item">
                <Chip status={r.status} />
                <span>{formatWhen(r.started || r.created)}</span>
                <small>{t(r.by_hand ? 'automations.runs.byHand' : 'automations.runs.byStart')}</small>
              </button>
            </li>
          ))}
        </ul>
      </nav>
      <div className="au-runs__main">
        {detail && (
          <>
            <div className="au-runs__bar">
              <Chip status={detail.run.status} />
              <span className="au-runs__when">{formatWhen(detail.run.started || detail.run.created)}</span>
              {detail.run.error && <span className="au-runs__err">{detail.run.error}</span>}
              <span className="au-runs__spacer" />
              <Tabs variant="pill" label={t('automations.runs.view')} value={view} onChange={setView} itemTestId="au-runs-view-"
                items={[{ id: 'graph', label: t('automations.runs.graph'), icon: 'nodes' }, { id: 'table', label: t('automations.runs.table'), icon: 'list' }]} />
              {!DONE.has(detail.run.status)
                ? <Button size="sm" icon="stop" busy={stopping} onClick={stop}>{t('automations.runs.stop')}</Button>
                : <Button size="sm" icon="refresh" onClick={() => onRunAgain(detail.run)} data-testid="au-run-again">{t('automations.runs.again')}</Button>}
            </div>
            {detail.run.status === 'waiting' && <Callout tone="warn" testId="au-run-waiting">{t('automations.runs.waiting')}</Callout>}
            {view === 'graph' ? (
              <div className="au-runs__graph">
                <GraphCanvas doc={doc} ctx={ctx} selected={picked} onSelect={setPicked} onChange={() => {}} readOnly states={states} />
              </div>
            ) : (
              <table className="au-table" data-testid="au-runs-table">
                <thead><tr><th>{t('automations.runs.step')}</th><th>{t('automations.runs.what')}</th><th>{t('automations.runs.statusCol')}</th></tr></thead>
                <tbody>
                  {ordered.map((s) => {
                    const r = records[s.id]
                    return (
                      <tr key={s.id} data-picked={picked === s.id || undefined}>
                        <td><button type="button" className="au-link-btn" onClick={() => setPicked(s.id)}>{stepTitle(s, ctx, t)}</button></td>
                        <td>{r ? r.error || (r.items ? t('automations.runs.items', { count: r.items }) : r.skip?.length ? t('automations.runs.skipped', { paths: r.skip.join(', ') }) : t(`automations.runs.what_${r.status}`, { defaultValue: '' })) : t('automations.runs.notReached')}</td>
                        <td>{r ? <Chip status={r.status} /> : '—'}</td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            )}
            {pickedStep && (
              <section className="au-run-step" data-testid="au-run-step">
                <h3>{stepTitle(pickedStep, ctx, t)} {rec && <Chip status={rec.status} />}</h3>
                {!rec && <p className="dk-hint">{t('automations.runs.notReached')}</p>}
                {rec?.error && <Callout tone="error" title={t('automations.runs.stepFailed')}>{rec.error}</Callout>}
                {rec?.status === 'waiting' && <p className="au-approval"><Icon name="shield" /> {t('automations.runs.waitingStep')}</p>}
                <div className="au-run-step__acts">
                  {rec?.chat_id && <Button size="sm" icon="chat" to={`/app/chats/${encodeURIComponent(rec.chat_id)}`}>{t('automations.runs.openChat')}</Button>}
                </div>
                {rec?.input && <><span className="dk-label">{t('automations.runs.input')}</span><Json value={rec.input} label={t('automations.runs.input')} /></>}
                {rec?.output && <><span className="dk-label">{t('automations.runs.output')}</span><Json value={rec.output} label={t('automations.runs.output')} /></>}
                {rec && !rec.input && !rec.output && <p className="dk-hint">{t('automations.runs.noDetails')}</p>}
              </section>
            )}
          </>
        )}
      </div>
    </div>
  )
}

// The runs of a one-step automation: the runs of its trigger, each with the
// chat it started.
export function TriggerRuns({ trigger }) {
  const { t } = useTranslation('agents')
  const [jobs, setJobs] = useState(null)
  const [error, setError] = useState(null)
  const load = useCallback(() => chatTriggersApi.runs(trigger.id)
    .then((r) => { setJobs((r.runs || []).map((x) => jobOfRun(x, trigger.id))); setError(null) }).catch(setError), [trigger.id])
  useEffect(() => {
    load()
    const id = setInterval(load, 10000)
    return () => clearInterval(id)
  }, [load])
  if (error) return <LoadError title={t('automations.runs.failed')} error={error} onRetry={load} />
  if (jobs && jobs.length === 0) return <EmptyState icon="history" title={t('automations.runs.noneTitle')} body={t('automations.runs.none')} testId="au-runs-empty" />
  return (
    <table className="au-table" data-testid="au-trigger-runs">
      <thead><tr><th>{t('automations.runs.when')}</th><th>{t('automations.runs.what')}</th><th>{t('automations.runs.statusCol')}</th></tr></thead>
      <tbody>
        {(jobs || []).map((j) => (
          <tr key={j.id}>
            <td>{formatWhen(j.created_at)}</td>
            <td>
              {j.chat_id ? <Link to={`/app/chats/${encodeURIComponent(j.chat_id)}`}>{t('automations.runs.openChat')}</Link> : j.reason || j.error || waitSentence(t, j.waiting) || '—'}
            </td>
            <td><Chip status={j.waiting ? 'inline' : j.status === 'handled' ? 'done' : j.status} /></td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}
