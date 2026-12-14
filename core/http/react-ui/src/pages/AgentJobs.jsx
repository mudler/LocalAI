/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { Fragment, useState, useCallback, useMemo } from 'react'
import { keepIfSame } from '../utils/sameData'
import { usePolling } from '../hooks/usePolling'
import { Link, useNavigate, useOutletContext } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { automationsApi, chatTriggersApi, workflowsApi } from '../utils/api'
import { approvalsSkipped, editorPath, workflowEditorPath } from '../utils/automationGraph'
import { TEMPLATES } from '../utils/automationTemplates'
import { deleteAutomation, isOn, setOn } from '../utils/automationState'
import { useAgentProjects } from '../hooks/useAgentProjects'
import { ProjectChip } from '../components/projects/ProjectChip'
import { filterByProject, projectOfTrigger, projectsWithTriggers } from '../utils/triggerProjects'
import { browserZone } from '../utils/chatTrigger'
import {
  failingTasks, groupByDay, jobDurationMs, jobOfRun, jobsOf, statusCounts, waitSentence, weekSummary,
} from '../utils/agentJobs'
import { formatDuration } from '../utils/agentRuns'
import ChatDeleteConfirm from '../components/ChatDeleteConfirm'
import ActionMenu from '../components/ActionMenu'
import { JobMark, JobStrip } from '../components/agents/JobBits'
import { jobSentence } from '../utils/agentJobText'
import { AgentViews, StatusMark } from '../components/agents/AgentBits'
import { ClockTime, OutputBlock, RelTime, RunItem } from '../components/agents/RunBits'
import ReportsTo from '../components/agents/ReportsTo'
import ImportDialog from '../components/automations/ImportDialog'
import ShapePreview from '../components/automations/ShapePreview'
import { EventSentence } from '../components/chat/EventHook'
import { useAddonIcons } from '../hooks/useAddonIcons'
import Icon from '../components/Icon'
import { Button, Callout, EmptyState, LoadError, Page, PageHeader, Segmented, SkeletonRows, StatusChip, Switch, Tag } from '../components/ui'
import './agents.css'
import './agent-jobs.css'
import './automations.css'

const STATUS_ORDER = ['done', 'failed', 'running', 'queued', 'skipped']
const PAGE = 30
const apis = { workflows: workflowsApi, triggers: chatTriggersApi }


// One sentence about the week, built from the jobs the server returned.
function WeekSentence({ jobs, tasks }) {
  const { t } = useTranslation('agents')
  if (jobs.length === 0) return <p className="aj-sum" data-testid="jobs-summary">{t('jobs.summary.none')}</p>
  const w = weekSummary(jobs)
  if (w.total === 0) return <p className="aj-sum" data-testid="jobs-summary">{t('jobs.summary.quiet')}</p>
  const parts = []
  if (w.finished) parts.push(t('jobs.summary.finished', { count: w.finished }))
  if (w.failed) parts.push(t('jobs.summary.failed', { count: w.failed }))
  if (w.stopped) parts.push(t('jobs.summary.stopped', { count: w.stopped }))
  if (w.active) parts.push(t('jobs.summary.running', { count: w.active }))
  const failing = failingTasks(tasks, jobs).map(x => x.name || x.id)
  const names = failing.length > 3
    ? t('jobs.summary.andMore', { names: failing.slice(0, 3).join(', '), count: failing.length - 3 })
    : failing.join(', ')
  return (
    <p className="aj-sum" data-testid="jobs-summary">
      <strong>{t('jobs.summary.lead', { count: w.total })}</strong>{' '}
      {parts.join(', ')}.
      {failing.length > 0 && <> {t('jobs.summary.lastFailed', { count: failing.length, names })}</>}
    </p>
  )
}

export default function AgentJobs() {
  const { addToast } = useOutletContext()
  const { t } = useTranslation(['agents', 'chats'])
  const navigate = useNavigate()
  const [tasks, setTasks] = useState([])
  const [jobs, setJobs] = useState([])
  const [proposals, setProposals] = useState([])
  // How each trigger starts, what it does and its status, by id.
  const [automations, setAutomations] = useState({})
  // The workflows: by the trigger that starts them, and the ones that run by hand only.
  const [workflows, setWorkflows] = useState([])
  const [stateFilter, setStateFilter] = useState('all')
  // An administrator turned off the approvals of the automations on this server.
  const [approvalsOff, setApprovalsOff] = useState(false)
  const { agents, projects } = useAgentProjects()
  const icons = useAddonIcons()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(null)
  const [off, setOff] = useState('')
  const [statusFilter, setStatusFilter] = useState('all')
  const [taskFilter, setTaskFilter] = useState('all')
  const [projectFilter, setProjectFilter] = useState('all')
  const [expanded, setExpanded] = useState(() => new Set())
  const [limit, setLimit] = useState(PAGE)
  const [toDelete, setToDelete] = useState(null)
  const [importing, setImporting] = useState(false)

  const fetchData = useCallback(async () => {
    try {
      const [list, props] = await Promise.all([chatTriggersApi.list(), chatTriggersApi.proposals().catch(() => ({ triggers: [] }))])
      const triggers = list.triggers || []
      setTasks(prev => keepIfSame(prev, triggers))
      // Best effort: a list without it still shows every trigger.
      const autoList = await automationsApi.list().catch(() => ({}))
      const auto = autoList.automations || []
      setApprovalsOff(Boolean(autoList.approvals_off))
      setAutomations(prev => keepIfSame(prev, Object.fromEntries(auto.map(a => [a.id, { start: a.start, does: a.does, status: a.status }]))))
      const wfs = await workflowsApi.list().then(r => r.workflows || []).catch(() => [])
      setWorkflows(prev => keepIfSame(prev, wfs))
      setProposals(prev => keepIfSame(prev, props.triggers || []))
      setOff('')
      // The runs of every trigger make the history: the server keeps them per trigger.
      // A failed read of one trigger's runs fails the poll (said in the page,
      // rows kept) instead of showing that trigger as having no runs.
      const runs = await Promise.all(triggers.map(x => chatTriggersApi.runs(x.id).then(r => (r.runs || []).map(run => jobOfRun(run, x.id)))))
      setJobs(prev => keepIfSame(prev, runs.flat()))
      setError(null)
    } catch (err) {
      // Said in the page; a failed poll keeps the rows already on screen.
      if (err?.status === 409 && err.body?.error?.type === 'triggers_off') setOff(err.body.error.message)
      else setError(err)
    } finally {
      setLoading(false)
    }
  }, [])

  // Pauses while the tab is hidden.
  usePolling(fetchData, 5000)

  // Names of the agents, for the line under a trigger. Best effort.
  const agentName = (id) => agents.find(a => a.id === id)?.name || ''

  const taskById = useMemo(() => new Map(tasks.map(x => [x.id, x])), [tasks])

  const nameOf = useMemo(() => {
    const map = new Map()
    for (const task of tasks) map.set(task.id, task.name || task.id)
    return (job) => map.get(job.task_id) || job.task_id || t('jobs.history.unknownTask')
  }, [tasks, t])

  const act = async (fn, done) => {
    try {
      await fn()
      if (done) addToast(done, 'success')
      fetchData()
    } catch (err) {
      addToast(t('jobs.actionFailed', { message: err.message }), 'error')
    }
  }

  const flowOf = useMemo(() => new Map(workflows.filter(w => w.trigger_id).map(w => [w.trigger_id, w])), [workflows])
  const byHand = useMemo(() => workflows.filter(w => !w.trigger_id), [workflows])
  const onOf = (task) => isOn(task, flowOf.get(task.id))

  const toggleEnabled = async (task) => {
    const enabled = !onOf(task)
    const wf = flowOf.get(task.id)
    setTasks(prev => prev.map(x => (x.id === task.id ? { ...x, enabled } : x)))
    if (wf) setWorkflows(prev => prev.map(w => (w.id === wf.id ? { ...w, enabled } : w)))
    try {
      await setOn(task, wf, enabled, apis)
      addToast(t(enabled ? 'jobs.tasks.turnedOn' : 'jobs.tasks.turnedOff', { name: task.name }), 'success')
    } catch (err) {
      setTasks(prev => prev.map(x => (x.id === task.id ? { ...x, enabled: task.enabled } : x)))
      if (wf) setWorkflows(prev => prev.map(w => (w.id === wf.id ? { ...w, enabled: wf.enabled } : w)))
      addToast(t(err?.body?.problems?.length ? 'automations.list.hasProblems' : 'jobs.tasks.toggleFailed', { message: err.message, name: task.name }), 'error')
    }
  }

  const toggleFlow = async (wf) => {
    const enabled = !wf.enabled
    setWorkflows(prev => prev.map(w => (w.id === wf.id ? { ...w, enabled } : w)))
    try {
      await setOn(null, wf, enabled, apis)
    } catch (err) {
      setWorkflows(prev => prev.map(w => (w.id === wf.id ? { ...w, enabled: wf.enabled } : w)))
      addToast(t(err?.body?.problems?.length ? 'automations.list.hasProblems' : 'jobs.tasks.toggleFailed', { message: err.message, name: wf.name }), 'error')
    }
  }

  const remove = async (task) => {
    setToDelete(null)
    await act(() => deleteAutomation(task, flowOf.get(task.id), apis), t('jobs.tasks.deleted'))
  }

  const toggleRow = (id) => setExpanded(prev => {
    const next = new Set(prev)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    return next
  })

  // The project filter narrows the triggers and, with them, the history.
  const projectOptions = useMemo(() => projectsWithTriggers(tasks, agents, projects), [tasks, agents, projects])
  const shownTasks = useMemo(() => filterByProject(tasks, agents, projectFilter), [tasks, agents, projectFilter])
  const stateOf = (task) => (onOf(task) ? (automations[task.id]?.status === 'needs_attention' ? 'needs_attention' : 'on') : 'paused')
  const listed = stateFilter === 'all' ? shownTasks : shownTasks.filter(x => stateOf(x) === stateFilter)
  const shownIds = useMemo(() => new Set(shownTasks.map(x => x.id)), [shownTasks])
  // A filter that names a project with no trigger now (the last one was deleted) must not hide everything.
  const projectFiltered = projectFilter !== 'all'
  const byProject = projectFiltered ? jobs.filter(j => shownIds.has(j.task_id)) : jobs

  // History: by trigger first, so the status counts follow the trigger chosen.
  const byTask = taskFilter === 'all' ? byProject : byProject.filter(j => j.task_id === taskFilter)
  const counts = statusCounts(byTask)
  const shown = statusFilter === 'all' ? byTask : byTask.filter(j => j.status === statusFilter)
  const visibleGroups = groupByDay(shown.slice(0, limit))
  const filtered = statusFilter !== 'all' || taskFilter !== 'all' || projectFiltered

  const emptyTasks = !loading && !error && tasks.length === 0 && proposals.length === 0
  // On an empty page the empty state carries the primary action.
  const header = (
    <>
      <PageHeader
        title={t('automations.title')}
        supporting={t('automations.subtitle')}
        actions={!off && (
          <>
            <Button icon="upload" onClick={() => setImporting(true)} data-testid="import-automation">{t('automations.import.openDialog')}</Button>
            {!emptyTasks && <Button variant="primary" icon="plus" onClick={() => navigate('/app/automations/new')} data-testid="new-automation">{t('automations.new')}</Button>}
          </>
        )}
      />
      <AgentViews />
    </>
  )

  if (off) {
    return (
      <Page className="ag-page aj-page" data-testid="jobs-page">
        {header}
        <div role="note"><EmptyState variant="unavailable" title={off} /></div>
      </Page>
    )
  }

  return (
    <Page className="ag-page aj-page" data-testid="jobs-page">
      {header}

      {loading ? (
        <div aria-label={t('jobs.loading')}><SkeletonRows count={3} /></div>
      ) : error && tasks.length === 0 ? (
        <LoadError title={t('load.triggers')} error={error} onRetry={fetchData} />
      ) : (
        <>
          {error && <LoadError title={t('load.triggersStale')} error={error} onRetry={fetchData} />}
          {approvalsOff && (
            <Callout tone="warn" testId="automations-approvals-off" title={t('automations.approvalsOff.title')}>
              {t('automations.approvalsOff.body')}
            </Callout>
          )}
          {proposals.length > 0 && (
            <section className="aj-sec" aria-labelledby="aj-prop-h" data-testid="proposals">
              <div className="aj-sec__head"><h2 className="ag-label" id="aj-prop-h">{t('chats:triggersPage.proposals')}</h2></div>
              <p className="ag-note">{t('chats:triggersPage.proposalsNote')}</p>
              <div className="ag-runs">
                {proposals.map(p => (
                  <div key={p.id} className="aj-proposal" data-testid="proposal-row">
                    <div className="aj-proposal__text">
                      <span className="aj-name">{p.name}</span>
                      <span className="aj-sub__text">{p.summary}</span>
                      <span className="ag-muted ag-small">{p.prompt}</span>
                    </div>
                    <div className="aj-acts">
                      <Button variant="primary" size="sm" onClick={() => act(() => chatTriggersApi.confirm(p.id, browserZone()))}>{t('chats:triggersPage.confirm')}</Button>
                      <Button variant="ghost" size="sm" onClick={() => act(() => chatTriggersApi.dismiss(p.id))}>{t('chats:triggersPage.dismiss')}</Button>
                    </div>
                  </div>
                ))}
              </div>
            </section>
          )}

          {emptyTasks ? (
            <EmptyState
              testId="jobs-empty"
              title={t('jobs.empty.title')}
              body={t('jobs.empty.text')}
              steps={[t('jobs.empty.step1'), t('jobs.empty.step2'), t('jobs.empty.step3')]}
              actions={<Button variant="primary" icon="plus" onClick={() => navigate('/app/automations/new')}>{t('automations.new')}</Button>}
            >
              <div className="aj-templates" data-testid="au-templates">
                <h3 className="aj-templates__title">{t('automations.templates.title')}</h3>
                <ul className="aj-templates__list">
                  {TEMPLATES.map((tpl) => (
                    <li key={tpl.id} className="aj-template" data-testid={`au-template-${tpl.id}`}>
                      <span className="ag-tile" aria-hidden="true"><Icon name={tpl.icon} /></span>
                      <span className="aj-template__main">
                        <span className="aj-template__name">{t(`automations.templates.${tpl.id}.name`)}</span>
                        <span className="ag-muted">{t(`automations.templates.${tpl.id}.text`)}</span>
                      </span>
                      <Button size="sm" to={`/app/automations/new?template=${tpl.id}`}>{t('automations.templates.use')}</Button>
                    </li>
                  ))}
                </ul>
              </div>
            </EmptyState>
          ) : (
            <>
              <section className="aj-sec" aria-labelledby="aj-tasks-h">
                <h2 className="dk-sr-only" id="aj-tasks-h">{t('jobs.tasks.title', { count: tasks.length })}</h2>
                {tasks.length === 0 ? (
                  <p className="ag-note">{t('jobs.tasks.noneYet')}</p>
                ) : (
                  <>
                  {(projectOptions.length > 0 || projectFiltered) && (
                    <div className="aj-toolbar aj-toolbar--projects">
                      <span className="dk-select-wrap aj-taskfilter">
                        <select className="dk-select" value={projectFilter} onChange={(e) => { setProjectFilter(e.target.value); setTaskFilter('all') }} aria-label={t('jobs.projectFilter.label')} data-testid="jobs-project-filter">
                          <option value="all">{t('jobs.projectFilter.all')}</option>
                          {projectOptions.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
                          <option value="none">{t('jobs.projectFilter.none')}</option>
                        </select>
                      </span>
                    </div>
                  )}
                  {shownTasks.length > 0 && <div className="aj-toolbar">
                    <Segmented
                      label={t('automations.list.filter')}
                      value={`state-${stateFilter}`}
                      onChange={(id) => setStateFilter(id.slice('state-'.length))}
                      itemTestId="au-filter-"
                      options={['all', 'on', 'paused', 'needs_attention'].map(id => ({ id: `state-${id}`, label: t(`automations.status.${id}`), count: id === 'all' ? shownTasks.length : shownTasks.filter(x => stateOf(x) === id).length }))}
                    />
                  </div>}
                  {shownTasks.length > 0 && listed.length === 0 && <p className="ag-note">{t('automations.list.noneWithStatus')}</p>}
                  {shownTasks.length === 0 && (
                    <EmptyState
                      testId="jobs-project-empty"
                      level={3}
                      variant="no-results"
                      title={t('jobs.projectFilter.empty')}
                      actions={<Button variant="ghost" size="sm" onClick={() => setProjectFilter('all')}>{t('jobs.history.clearFilters')}</Button>}
                    />
                  )}
                  <ul className="ag-list aj-tasks" data-testid="jobs-tasks" aria-label={t('jobs.tasks.caption')}>
                    {listed.map(task => (
                      <TriggerRow
                        key={task.id}
                        task={task}
                        does={flowOf.get(task.id) ? 'flow' : automations[task.id]?.does || (task.watch ? 'remind' : 'ask')}
                        on={onOf(task)}
                        state={stateOf(task)}
                        project={projectOfTrigger(task, agents, projects)}
                        skipped={approvalsSkipped(flowOf.get(task.id))}
                        jobs={jobsOf(jobs, task.id)}
                        agent={agentName(task.agent_id)}
                        icons={icons}
                        onToggle={() => toggleEnabled(task)}
                        onRun={() => act(() => chatTriggersApi.run(task.id), t('jobs.tasks.started', { name: task.name || task.id }))}
                        onOpen={() => navigate(`${editorPath(task.id)}?tab=runs`)}
                        onEdit={() => navigate(editorPath(task.id))}
                        onDelete={() => setToDelete(task)}
                      />
                    ))}
                    {stateFilter === 'all' && !projectFiltered && byHand.map(wf => (
                      <WorkflowRow key={wf.id} wf={wf} onToggle={() => toggleFlow(wf)} />
                    ))}
                  </ul>
                  </>
                )}
              </section>

              <section className="aj-sec" aria-labelledby="aj-hist-h">
                <div className="aj-sec__head aj-sec__head--stack">
                  <h2 className="ag-h2" id="aj-hist-h">{t('jobs.history.title')}</h2>
                  <WeekSentence jobs={byProject} tasks={shownTasks} />
                </div>
                <div className="aj-toolbar">
                  <Segmented
                    label={t('jobs.history.filterStatus')}
                    value={statusFilter}
                    onChange={(s) => setStatusFilter(s)}
                    options={[{ id: 'all', label: t('jobs.history.all'), count: counts.all }, ...STATUS_ORDER.filter(s => counts[s] || statusFilter === s).map(s => ({ id: s, label: t(`jobs.status.${s}`), count: counts[s] || 0 }))]}
                  />
                  <span className="dk-select-wrap aj-taskfilter">
                    <select className="dk-select" value={taskFilter} onChange={(e) => setTaskFilter(e.target.value)} aria-label={t('jobs.history.filterTask')}>
                      <option value="all">{t('jobs.history.allTasks')}</option>
                      {shownTasks.map(task => <option key={task.id} value={task.id}>{task.name || task.id}</option>)}
                    </select>
                  </span>
                </div>

                {shown.length === 0 ? (
                  <EmptyState
                    testId="jobs-history-empty"
                    level={3}
                    variant={filtered ? 'no-results' : 'first-run'}
                    title={filtered ? t('jobs.history.emptyFiltered') : t('jobs.history.emptyTitle')}
                    body={filtered ? undefined : t('jobs.history.emptyText')}
                    actions={filtered && (
                      <Button variant="ghost" size="sm" onClick={() => { setStatusFilter('all'); setTaskFilter('all'); setProjectFilter('all') }}>
                        {t('jobs.history.clearFilters')}
                      </Button>
                    )}
                  />
                ) : (
                  <div className="aj-runs" data-testid="jobs-history" aria-label={t('jobs.history.caption')}>
                    {visibleGroups.map(g => (
                      <Fragment key={g.key}>
                        <h3 className="aj-day-head" data-day={g.key}>
                          {g.day ? t(`jobs.history.${g.day}`) : (g.date ? new Date(g.date).toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric', year: new Date(g.date).getFullYear() === new Date().getFullYear() ? undefined : 'numeric' }) : '')}
                        </h3>
                        <ul className="aj-runs__list">
                          {g.jobs.map(job => {
                            const name = nameOf(job)
                            const took = jobDurationMs(job)
                            return (
                              <RunItem
                                key={job.id}
                                open={expanded.has(job.id)}
                                onToggle={() => toggleRow(job.id)}
                                toggleLabel={t('jobs.history.details', { name })}
                                error={job.status === 'failed'}
                                data={{ 'data-job': job.id, 'data-status': job.status }}
                                status={<JobMark status={job.status} />}
                                title={<Link to={editorPath(job.task_id)}>{name}</Link>}
                                line={jobSentence(job, t)}
                                when={<ClockTime iso={job.started_at || job.created_at} />}
                                took={took != null ? formatDuration(took) : ''}
                              >
                                <JobDetail job={job} t={t} task={taskById.get(job.task_id)} icons={icons} />
                              </RunItem>
                            )
                          })}
                        </ul>
                      </Fragment>
                    ))}
                    {shown.length > limit && (
                      <div className="aj-more">
                        <Button variant="ghost" size="sm" icon="chevron-down" onClick={() => setLimit(l => l + PAGE)}>
                          {t('tasks.history.more', { count: Math.min(PAGE, shown.length - limit) })}
                        </Button>
                      </div>
                    )}
                  </div>
                )}
              </section>
            </>
          )}
        </>
      )}

      <ChatDeleteConfirm item={toDelete} kind="trigger" onConfirm={remove} onCancel={() => setToDelete(null)} />
      {importing && (
        <ImportDialog onClose={() => { setImporting(false); fetchData() }}
          onImported={(made) => navigate(made.trigger_id ? editorPath(made.trigger_id) : workflowEditorPath(made.workflow_id))} />
      )}
    </Page>
  )
}

// The open row of the history: why it failed or was skipped, the file that
// started it, and the way into the chat it started.
function JobDetail({ job, t, task, icons }) {
  const failed = job.status === 'failed'
  const why = job.reason || job.error || waitSentence(t, job.waiting)
  return (
    <div className={`aj-detail${failed ? ' aj-detail--failed' : ''}`} data-testid="job-detail">
      {why ? (
        <OutputBlock label={failed ? t('jobs.history.error') : t('jobs.history.reason')} text={why} tone={failed ? 'error' : undefined} testId="job-excerpt" />
      ) : (
        <p className="ag-note">{jobSentence(job, t)}</p>
      )}
      {job.file && <p className="ag-note">{t('jobs.history.file', { file: job.file })}</p>}
      {task && <p className="ag-note"><ReportsTo trigger={task} icons={icons} compact /></p>}
      {job.chat_id && (
        <div className="aj-detail__acts">
          <Link className="ag-link" to={`/app/chats/${encodeURIComponent(job.chat_id)}`}>{t('jobs.history.openRun')}</Link>
        </div>
      )}
    </div>
  )
}

// One automation: a tile for its kind, its name, what starts it and what it
// does in words, how its last runs went, and on/off with its word beside it,
// Run now and a menu. A chip shows only what needs a look: the last run
// failed. The words of the schedule are the server's ("Every weekday at
// 08:00").
function TriggerRow({ task, does, on, state, project, skipped, jobs, agent, icons, onToggle, onRun, onOpen, onEdit, onDelete }) {
  const { t } = useTranslation('agents')
  const last = jobs[0]
  const label = task.name || task.id
  const file = task.kind === 'file'
  const acts = (task.acts || []).length > 0
  return (
    <li className="ag-row aj-task" data-row data-task={label} data-off={!on || undefined}>
      <span className="ag-tile" aria-hidden="true"><Icon name={does === 'flow' ? 'nodes' : file ? 'folder' : task.kind === 'event' ? 'bolt' : 'clock'} /></span>
      <div className="ag-row__main">
        <Link className="ag-row__name" to={editorPath(task.id)}>{label}</Link>
        <span className="aj-task__desc aj-task__when">{task.kind === 'event' ? <EventSentence trigger={task} /> : (task.summary || t('jobs.tasks.noSchedule'))}</span>
        <span className="ag-meta">
          <ShapePreview does={does} />
          {state === 'needs_attention' && last?.status !== 'failed' && (
            <StatusChip tone="error" label={t('automations.status.needs_attention')} testId="au-status" />
          )}
          {does === 'flow'
            ? <span><Icon name="nodes" />{t('automations.list.steps')}</span>
            : agent
              ? <Link to={`/app/agents/${encodeURIComponent(task.agent_id)}`}><Icon name="robot" />{agent}</Link>
              : <span className="ag-mono"><Icon name="cube" />{task.model || t('jobs.tasks.noAgent')}</span>}
          {on && Date.parse(task.next_run || '') > Date.now() && <span><Icon name="calendar" />{t('jobs.tasks.next')} <RelTime iso={task.next_run} /></span>}
          {project && <ProjectChip project={project} testId="trigger-project" />}
          {acts && <Tag tone="warn" icon="shield" testId="au-acts">{t('automations.list.acts')}</Tag>}
          {skipped > 0 && <Tag tone="warn" icon="shield" testId="au-approvals-skipped">{t('automations.list.approvalsOff')}</Tag>}
          {does !== 'flow' && <ReportsTo trigger={task} icons={icons} compact />}
        </span>
      </div>
      <div className="ag-row__record">
        {last ? (
          <>
            <span className="aj-last">
              {last.status === 'failed'
                ? <StatusMark status="failed" label={t('jobs.tasks.lastRunFailedSentence')} />
                : <JobMark status={last.status} />}
              <RelTime className="ag-muted" iso={last.started_at || last.created_at} />
            </span>
            <JobStrip jobs={jobs} />
          </>
        ) : <span className="ag-muted">{t('jobs.tasks.neverRun')}</span>}
      </div>
      <div className="ag-row__end">
        <span className="au-onoff" data-testid="au-onoff">
          <Switch checked={on} onChange={onToggle} label={t('jobs.tasks.toggleLabel', { name: label })} />
          <span aria-hidden="true">{t(on ? 'automations.list.on' : 'automations.list.off')}</span>
        </span>
        <Button size="sm" icon="play" className="aj-task__run" onClick={onRun} aria-label={t('jobs.tasks.runNow')}><span className="aj-acts__word">{t('jobs.tasks.runNow')}</span></Button>
        <ActionMenu
          ariaLabel={t('jobs.tasks.moreFor', { name: label })}
          items={[
            { key: 'run', icon: 'play', label: t('jobs.tasks.runNow'), onClick: onRun },
            { key: 'edit', icon: 'edit', label: t('automations.list.edit'), onClick: onEdit },
            { key: 'open', icon: 'history', label: t('automations.list.runs'), onClick: onOpen },
            { divider: true },
            { key: 'delete', icon: 'trash', label: t('jobs.tasks.delete'), danger: true, onClick: onDelete },
          ]}
        />
      </div>
    </li>
  )
}

// A workflow with no trigger: it runs only when someone starts it.
function WorkflowRow({ wf, onToggle }) {
  const { t } = useTranslation('agents')
  const to = workflowEditorPath(wf.id)
  return (
    <li className="ag-row aj-task" data-row data-task={wf.name} data-off={!wf.enabled || undefined} data-testid="au-workflow-row">
      <span className="ag-tile" aria-hidden="true"><Icon name="nodes" /></span>
      <div className="ag-row__main">
        <Link className="ag-row__name" to={to}>{wf.name || wf.id}</Link>
        <span className="aj-task__desc aj-task__when">{wf.description || t('automations.list.byHand')}</span>
        <span className="ag-meta">
          <ShapePreview does="flow" />
          <span><Icon name="nodes" />{t('automations.list.stepCount', { count: (wf.steps || []).filter(s => s.kind !== 'start').length })}</span>
          {(wf.problems || []).length > 0 && <StatusChip tone="warn" label={t('automations.list.problems', { count: wf.problems.length })} />}
          {approvalsSkipped(wf) > 0 && <Tag tone="warn" icon="shield" testId="au-approvals-skipped">{t('automations.list.approvalsOff')}</Tag>}
        </span>
      </div>
      <div className="ag-row__record"><span className="ag-muted">{t('automations.list.byHandShort')}</span></div>
      <div className="ag-row__end">
        <span className="au-onoff">
          <Switch checked={!!wf.enabled} onChange={onToggle} label={t('jobs.tasks.toggleLabel', { name: wf.name })} />
          <span aria-hidden="true">{t(wf.enabled ? 'automations.list.on' : 'automations.list.off')}</span>
        </span>
        <Button size="sm" icon="edit" to={to}>{t('automations.list.edit')}</Button>
      </div>
    </li>
  )
}
