/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useOutletContext, useParams, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { chatTriggersApi, filesApi } from '../utils/api'
import { useAgentProjects } from '../hooks/useAgentProjects'
import { useAddonIcons } from '../hooks/useAddonIcons'
import { allowedFolders, folderProblem } from '../utils/triggerProjects'
import { deliveryChoice, deliveryOptions } from '../utils/triggerDelivery'
import { MIN_SECRET } from '../utils/automationForm'
import { filesOff } from '../utils/chatAgents'
import { projectOfAgent } from '../utils/triggerProjects'
import { draftFields, setupProblem, startPorts } from '../utils/automationDraft'
import { useDescribedStarts } from '../hooks/useDescribedStarts'
import {
  DO, agentReadsOutside, autoLink, connect, isSimple, localProblems, newStepId, placeNew, singleStep, workflowWrite,
} from '../utils/automationGraph'
import { ADDABLE, kindOf } from '../components/automations/nodes/registry'
import { useAutomationDoc, useSaveAutomation } from '../hooks/useAutomationDoc'
import { useAutomationActions } from '../hooks/useAutomationActions'
import { useWorkflowCheck } from '../hooks/useWorkflowCheck'
import EditorHeader from '../components/automations/editor/EditorHeader'
import UnsavedChangesGuard from '../components/UnsavedChangesGuard'
import ActionMenu from '../components/ActionMenu'
import ConfirmDialog from '../components/ConfirmDialog'
import AdvancedSettings from '../components/automations/AdvancedSettings'
import GraphCanvas from '../components/automations/editor/GraphCanvas'
import { heightOf, problemText, stepTitle } from '../components/automations/editor/bits'
import StepPanel from '../components/automations/editor/StepPanel'
import AboutPanel from '../components/automations/editor/AboutPanel'
import FormView from '../components/automations/editor/FormView'
import { TriggerRuns, WorkflowRuns } from '../components/automations/editor/RunsView'
import WatchReminders from '../components/WatchReminders'
import Icon from '../components/Icon'
import { Button, Callout, LoadError, Page, PaneLayout, SidePane, SkeletonRows } from '../components/ui'
import './agents.css'
import './agent-jobs.css'
import './automations.css'
import './automation-editor.css'

const WIDE = '(min-width: 1280px)'
const isWide = () => typeof window !== 'undefined' && !!window.matchMedia?.(WIDE).matches

// The editor of one automation. Every automation opens here, from a one-step
// watch, webhook, schedule or file to a workflow of many steps: the graph by
// default, the same thing as a form on its tab, and its runs. A one-step
// automation saves to its trigger; adding steps makes it a workflow of that
// trigger when it is saved.
export default function AutomationEditor() {
  const { id, wid } = useParams()
  const { t, i18n } = useTranslation(['agents', 'chats'])
  const { addToast } = useOutletContext()
  const [params, setParams] = useSearchParams()
  const view = params.get('view') === 'form' ? 'form' : 'graph'
  const tab = params.get('tab') === 'runs' ? 'runs' : 'edit'
  const runId = params.get('run') || ''
  const setParam = useCallback((patch) => setParams((p) => {
    const next = new URLSearchParams(p)
    for (const [k, v] of Object.entries(patch)) { if (v) next.set(k, v); else next.delete(k) }
    return next
  }, { replace: true }), [setParams])

  const state = useAutomationDoc({ id, wid, language: i18n.language })
  const {
    loaded, loadError, reload, d, set, doc, setDoc, meta, setMeta, touched, setTouched, delivery, setDelivery, saving, problem, setProblem, serverProblems,
  } = state
  const [selected, setSelected] = useState('')
  const [aboutOpen, setAboutOpen] = useState(isWide)
  const [sources, setSources] = useState([])
  const [folders, setFolders] = useState([])
  const [destinations, setDestinations] = useState(null)
  const [destError, setDestError] = useState(null)
  const { agents, projects, reloadAgents } = useAgentProjects()
  const icons = useAddonIcons()

  const { starts: describedList, describe } = useDescribedStarts(loaded?.catalog?.starts, d, i18n.language)
  const catalog = useMemo(() => {
    const c = loaded?.catalog && { ...loaded.catalog, starts: describedList }
    if (!c) return c
    // An agent made after the catalog was read, or every agent when the
    // catalog failed, still shows: with its answer and no fields of its own.
    const known = new Set((c.agents || []).map((a) => a.id))
    const more = agents.filter((a) => !known.has(a.id))
      .map((a) => ({ id: a.id, name: a.name, description: a.description, takes: [], gives: [{ path: 'answer', type: 'text' }], addons: a.addons || [] }))
    return more.length ? { ...c, agents: [...(c.agents || []), ...more] } : c
  }, [loaded, describedList, agents])
  const trigger = loaded?.trigger || null
  const workflow = loaded?.workflow || null

  useEffect(() => {
    chatTriggersApi.sources(i18n.language).then((r) => setSources(r.sources || [])).catch(() => {})
    filesApi.list('/').then((r) => setFolders((r.entries || []).filter((n) => n.kind === 'dir').map((n) => n.path))).catch(() => {})
  }, [i18n.language])

  // The agent of a one-step automation lives in its step: the folders it may
  // watch and the channels it may report to follow that step.
  const doStep = doc.steps.find((s) => s.id === DO)
  const stepAgent = doStep && kindOf(doStep.kind).triggerTask?.(doStep).agentId
  const agentId = stepAgent ?? d.task.agentId
  useEffect(() => {
    if (!trigger) return undefined
    let live = true
    chatTriggersApi.destinations(agentId, trigger.id)
      .then((r) => { if (live) { setDestinations(r); setDestError(null) } })
      .catch((e) => { if (live) setDestError(e) })
    return () => { live = false }
  }, [agentId, trigger])

  const simple = !workflow && isSimple(doc)
  const picked = agents.find((a) => a.id === agentId)
  const allowed = useMemo(() => allowedFolders(picked), [picked])
  const folderIssue = d.kind === 'file' ? folderProblem(d.task.folder, allowed) : ''
  const fields = useMemo(() => draftFields(d, catalog?.starts), [d, catalog])
  const options = useMemo(() => deliveryOptions(destinations, { keepable: deliveryChoice(trigger).key === 'keep' }), [destinations, trigger])
  const startOf = catalog?.starts?.find((s) => s.kind === 'event' && s.addon === d.start.addon && (d.start.types.length === 0 || d.start.types.includes(s.type)))

  // Whether the start reads what other people write (mail, calls of a webhook,
  // items an add-on watches), or an agent step may read it with its add-on
  // tools. Text in it could steer what an agent sends.
  const outsideStart = d.kind === 'webhook' || (d.kind === 'changes' && startOf?.detect === 'watch')
  const base = useMemo(() => {
    const c = {
      picked, reloadAgents, catalog: catalog || { starts: [], actions: [], agents: [] }, describe, simple, trigger, workflow, d, set, sources, folders, allowed, folderIssue, noFiles: !!picked && filesOff(picked),
      draftFields: fields, startFields: trigger ? startPorts(d, catalog?.starts) : [], destinations, destError, icons,
      delivery, setDelivery: (v) => { setTouched(true); setDelivery(v) }, deliveryOptions: options,
      startTitle: trigger ? t(`automations.kind.${d.kind}.title`) : t('automations.editor.byHandTitle'),
    }
    c.outside = (s) => agentReadsOutside(s, c, outsideStart)
    // Any add-on start counts here (mail, items, events): the warning on a
    // step that can send or delete without asking first.
    c.outsideAny = (s) => agentReadsOutside(s, c, outsideStart || d.kind === 'changes')
    return c
  }, [catalog, simple, trigger, workflow, d, set, sources, folders, allowed, folderIssue, fields, destinations, destError, icons, delivery, options, outsideStart, picked, reloadAgents, t, describe, setDelivery, setTouched])

  // The server checks the graph a moment after each change: its problems,
  // and which steps ask first.
  const checkBody = useMemo(() => (loaded?.catalog && !simple ? workflowWrite(doc, { ...meta, name: meta.name || 'x', trigger_id: trigger?.id }, base) : null),
    [loaded, simple, doc, meta, trigger, base])
  const checked = useWorkflowCheck(checkBody, workflow)
  const ctx = useMemo(() => ({
    ...base, approvals: checked.approvals, acts: meta.acts || [], projectId: meta.project_id || '',
    setActs: (acts) => setMeta({ acts }),
  }), [base, checked, meta.acts, meta.project_id]) // eslint-disable-line react-hooks/exhaustive-deps

  const titleOf = (sid) => {
    const s = doc.steps.find((x) => x.id === sid)
    return s ? stepTitle(s, ctx, t) : sid
  }

  // What is wrong, from the server (the last save) and from the editor.
  const problems = useMemo(() => {
    if (!loaded?.catalog) return []
    const out = []
    if (simple) {
      const step = singleStep(doc)
      for (const p of kindOf(step.kind).triggerProblems?.(step) || []) out.push({ step: step.id, ...p })
    } else {
      out.push(...localProblems(doc, ctx))
      const local = new Set(out.map((p) => `${p.step}|${p.input || ''}|${p.code}`))
      for (const p of checked.problems ?? serverProblems) if (!local.has(`${p.step}|${p.field || ''}|${p.code}`)) out.push(p)
    }
    if (d.kind === 'webhook' && d.hook.mode === 'own' && d.hook.secret && d.hook.secret.length < MIN_SECRET) out.push({ step: 'start', code: 'local.secret' })
    if (trigger) {
      const setup = setupProblem(d, catalog?.starts, d.does === 'remind' ? 'remind' : 'ask')
      if (setup) out.push({ step: 'start', code: setup.oneType ? 'local.one_type' : setup.pickType ? 'local.pick_type' : 'local.setup', field: setup.missing || '' })
    }
    if (folderIssue && folderIssue !== 'empty') out.push({ step: 'start', code: 'local.folder' })
    return out
  }, [loaded, simple, doc, ctx, serverProblems, checked, d, folderIssue, trigger, catalog])
  const problemsByStep = useMemo(() => {
    const m = {}
    for (const p of problems) if (p.step) m[p.step] = (m[p.step] || 0) + 1
    return m
  }, [problems])

  const changeDoc = (next, how = {}) => {
    setTouched(true)
    const edited = how.step && next.steps.find((s) => s.id === how.step)
    setDoc(edited && kindOf(edited.kind).autoLinks ? autoLink(next, how.step, ctx) : next)
  }

  const addStep = (kind) => {
    const k = kindOf(kind)
    const sid = newStepId(doc, kind)
    const after = selected && doc.steps.some((s) => s.id === selected) ? selected : [...doc.steps].filter((s) => !kindOf(s.kind).local).sort((a, b) => b.x - a.x)[0]?.id
    const at = placeNew(doc, after, heightOf(ctx))
    let next = { ...doc, steps: [...doc.steps, { id: sid, kind, x: at.x, y: at.y, config_version: 1, ...(k.create ? k.create(ctx) : { config: {} }) }] }
    if (after && !kindOf(doc.steps.find((s) => s.id === after)?.kind).local) {
      const r = connect(next, { from: after, to: sid })
      if (r.doc) next = r.doc
    }
    changeDoc(next)
    setSelected(sid)
    if (view !== 'graph') setParam({ view: '' })
  }

  const addItems = ADDABLE.map((kind) => ({
    key: kind, icon: kindOf(kind).icon, label: t(kindOf(kind).label), description: t(`automations.add.${kind}`), testId: `au-add-${kind}`,
    disabled: kindOf(kind).available?.(ctx) === false,
    onClick: () => addStep(kind),
  }))

  const { save, fail } = useSaveAutomation({ state, wid, problems, simple, fields, catalog, ctx, titleOf, t, addToast })
  const { on, busy, tests, deleting, setDeleting, toggle, testRun, testStep, exportFile, remove } = useAutomationActions({ state, save, fail, setParam, t, addToast })

  const back = <Link className="ag-back" to="/app/automations"><Icon name="arrow-left" /> {t('automations.title')}</Link>
  if (loadError) return <Page className="ag-page aj-page">{back}<LoadError title={t('automations.editor.loadFailed')} error={loadError} onRetry={reload} /></Page>
  if (!loaded) return <Page className="ag-page aj-page">{back}<SkeletonRows count={4} /></Page>
  if (loaded.missing) {
    return (
      <Page className="ag-page aj-page" data-testid="au-missing">
        {back}
        <Callout tone="warn" title={t('automations.editor.missingTitle')}>{t('automations.editor.missing')}</Callout>
      </Page>
    )
  }

  const sel = doc.steps.find((s) => s.id === selected)
  const paneOpen = tab === 'edit' && view === 'graph' && (!!sel || aboutOpen)
  const fatal = problems.filter((p) => p.fatal || String(p.code).startsWith('local.')).length
  const advanced = trigger ? (
    <AdvancedSettings d={d} set={set} picked={picked} delivery={delivery} onDelivery={ctx.setDelivery} options={options}
      destinations={destinations} destError={destError} icons={icons} answer={false} trigger={trigger} onAgentAllowed={reloadAgents} />
  ) : null

  return (
    <Page className="ag-page au-editor-page" data-testid="au-editor">
      <UnsavedChangesGuard when={touched && !saving} />
      <EditorHeader back={back} name={meta.name} on={on} trigger={trigger} workflow={workflow} tab={tab} view={view} setParam={setParam}
        busy={busy} saving={saving} touched={touched} onAbout={() => { setSelected(''); setAboutOpen(true) }} onExport={exportFile}
        onDelete={() => setDeleting(true)} onTestRun={testRun} onSave={save} onToggle={toggle} />

      {problem && <Callout tone="error" testId="au-editor-problem" role="alert">{problem}</Callout>}
      {loaded.catalogError && <Callout tone="warn" testId="au-catalog-failed">{t('automations.catalogFailed')}</Callout>}
      {!workflow && !simple && tab === 'edit' && (
        <Callout tone="info" testId="au-becomes-workflow">{t(trigger?.enabled ? 'automations.editor.becomesWorkflowOn' : 'automations.editor.becomesWorkflow')}</Callout>
      )}
      {workflow && trigger && !workflow.enabled && trigger.enabled && (
        <Callout tone="warn" testId="au-skipping">{t('automations.editor.skipping')}</Callout>
      )}

      {tab === 'runs' && (
        <div className="au-runs-wrap">
          {workflow
            ? <WorkflowRuns workflow={workflow} doc={doc} ctx={ctx} runId={runId} onRun={(rid) => setParam({ run: rid })} onRunAgain={(r) => testRun(r.input)} addToast={addToast} />
            : <TriggerRuns trigger={trigger} />}
          {trigger?.watch && (
            <section className="au-reminders">
              <h2>{t('automations.editor.reminders')}</h2>
              <WatchReminders watch={trigger} />
            </section>
          )}
        </div>
      )}

      {tab === 'edit' && view === 'form' && (
        <FormView ctx={ctx} doc={doc} onChange={changeDoc} meta={meta} setMeta={setMeta} advanced={advanced}
          onEditStep={(sid) => { setSelected(sid); setParam({ view: '' }) }} onAddSteps={() => { setParam({ view: '' }); setAboutOpen(true) }} />
      )}

      {tab === 'edit' && view === 'graph' && (
        <PaneLayout className="au-editor">
          <div className="au-editor__main">
            <GraphCanvas doc={doc} ctx={ctx} selected={selected} onSelect={(sid) => { setSelected(sid); if (!sid && !isWide()) setAboutOpen(false) }}
              onChange={changeDoc} onError={(code) => setProblem(t(`automations.graph.refused.${code}`))} problemsByStep={problemsByStep}
              toolbar={<ActionMenu label={t('automations.graph.add')} buttonVariant="primary" buttonIcon="plus" buttonTestId="au-add-step" items={addItems} />} />
            {!paneOpen && (
              <div className="au-editor__peek">
                <Button size="sm" icon={fatal ? 'alert-circle' : 'info'} onClick={() => setAboutOpen(true)} data-testid="au-open-about">
                  {fatal ? t('automations.problems.title', { count: fatal }) : t('automations.editor.about')}
                </Button>
              </div>
            )}
          </div>
          <SidePane open={paneOpen} wide className="au-pane" title={sel ? stepTitle(sel, ctx, t) : t('automations.editor.about')} testId="au-pane"
            onClose={() => { setSelected(''); setAboutOpen(false) }}>
            {sel ? (
              <StepPanel key={sel.id} step={sel} doc={doc} ctx={ctx} onChange={changeDoc} onSelect={setSelected}
                onTest={!simple ? () => testStep(sel.id) : null} testing={!!tests[sel.id]?.busy} test={tests[sel.id]} tests={tests}
                problems={problems.filter((p) => p.step === sel.id).map((p) => ({ ...p, text: problemText(p, t, titleOf) }))} />
            ) : (
              <>
                <AboutPanel meta={meta} setMeta={setMeta} problems={problems} onSelect={setSelected} titleOf={titleOf} doc={doc} ctx={ctx} workflow={!simple}
                  project={projectOfAgent(picked, projects)} projects={projects} />
                {trigger && <details className="au-insp-sec au-about-adv"><summary>{t('automations.advanced')}</summary>{advanced}</details>}
              </>
            )}
          </SidePane>
        </PaneLayout>
      )}

      <ConfirmDialog open={deleting} danger title={t('automations.editor.deleteTitle')} message={t('automations.editor.deleteBody', { name: meta.name })}
        confirmLabel={t('automations.editor.delete')} onConfirm={remove} onCancel={() => setDeleting(false)} />
    </Page>
  )
}
