/* eslint-disable no-unused-vars -- components used only inside JSX look unused to this config, which has no eslint-plugin-react */
import { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useOutletContext, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { automationsApi, chatProjectsApi, chatTriggersApi, filesApi, workflowsApi } from '../utils/api'
import { apiUrl } from '../utils/basePath'
import { useAgentProjects } from '../hooks/useAgentProjects'
import { useAddonIcons } from '../hooks/useAddonIcons'
import { agentLabel, allowedFolders, defaultFolder, firstProjectAgent, folderProblem, projectOfAgent } from '../utils/triggerProjects'
import { ProjectChip } from '../components/projects/ProjectChip'
import { hookUrl } from '../utils/chatTrigger'
import { offsetWords, watchProblem } from '../utils/watch'
import { deliveryChoice, deliveryOptions, deliveryPayload } from '../utils/triggerDelivery'
import { MIN_SECRET, sampleFields } from '../utils/automationForm'
import { addonsOf, canRemind as canRemindOf, draftFields, emptyDraft, keepFieldsBody, setupEvent, setupProblem, triggerBody } from '../utils/automationDraft'
import { useDescribedStarts } from '../hooks/useDescribedStarts'
import { COLUMN, editorPath } from '../utils/automationGraph'
import { createAutomation } from '../utils/automationState'
import { CAP_CHAT } from '../utils/capabilities'
import { filesOff } from '../utils/chatAgents'
import ModelPicker from '../components/ModelPicker'
import UnsavedChangesGuard from '../components/UnsavedChangesGuard'
import WatchFields from '../components/WatchFields'
import StartFields from '../components/automations/StartFields'
import AdvancedSettings from '../components/automations/AdvancedSettings'
import { Choices, CopyRow, Section } from '../components/automations/WizardBits'
import { CallerSetup, Reach } from '../components/automations/WebhookHelp'
import Icon from '../components/Icon'
import { Button, Callout, LoadError, Page, PageHeader, SkeletonRows, Switch } from '../components/ui'
import { templateDraft } from '../utils/automationTemplates'
import './agents.css'
import './agent-jobs.css'
import './automations.css'

// The wizard of a new automation: when it happens, the data it receives, only
// when, and what to do. Everything about add-ons comes from the catalog.
export default function AutomationNew() {
  const { t, i18n } = useTranslation(['agents', 'chats'])
  const navigate = useNavigate()
  const { addToast } = useOutletContext()
  const [d, setD] = useState(emptyDraft)
  const [touched, setTouched] = useState(false)
  const [declared, setCatalog] = useState(null)
  const [catalogError, setCatalogError] = useState(null)
  const [attempt, setAttempt] = useState(0)
  const [sources, setSources] = useState([])
  const [folders, setFolders] = useState([])
  const [destinations, setDestinations] = useState(null)
  const [destError, setDestError] = useState(null)
  const [delivery, setDelivery] = useState(() => deliveryChoice(null))
  const [saving, setSaving] = useState(false)
  const [problem, setProblem] = useState('')
  const [created, setCreated] = useState(null)
  const { agents, projects, reloadAgents } = useAgentProjects()
  const icons = useAddonIcons()
  const set = (patch) => { setTouched(true); setProblem(''); setD((p) => ({ ...p, ...patch })) }
  const setTask = (task) => set({ task })
  const [params] = useSearchParams()

  // From an agent or a project page: start with that agent, or with the first
  // agent of the project that can work.
  const agentParam = params.get('agent')
  const projectParam = params.get('project')
  // From a template of the empty list: its start and what to do.
  const templateParam = params.get('template')
  useEffect(() => {
    if (templateParam) setD((p) => templateDraft(p, templateParam, t(`automations.templates.${templateParam}.prompt`, { defaultValue: '' })))
  }, [templateParam]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!agents.length) return undefined
    let live = true
    const apply = (id) => { if (live && agents.some((a) => a.id === id)) setD((p) => (p.task.agentId ? p : { ...p, task: { ...p.task, agentId: id } })) }
    if (agentParam) apply(agentParam)
    else if (projectParam) chatProjectsApi.agents(projectParam).then((r) => { const a = firstProjectAgent(r.agents); if (a) apply(a.id) }).catch(() => {})
    return () => { live = false }
  }, [agents, agentParam, projectParam])

  useEffect(() => {
    let live = true
    setCatalogError(null)
    automationsApi.catalog(i18n.language)
      .then((r) => { if (live) setCatalog(r.starts || []) })
      .catch((e) => { if (live) setCatalogError(e) })
    chatTriggersApi.sources(i18n.language).then((r) => { if (live) setSources(r.sources || []) }).catch(() => {})
    return () => { live = false }
  }, [i18n.language, attempt])
  useEffect(() => {
    filesApi.list('/').then((r) => setFolders((r.entries || []).filter((n) => n.kind === 'dir').map((n) => n.path))).catch(() => {})
  }, [])

  const agentId = d.task.agentId
  useEffect(() => {
    let live = true
    chatTriggersApi.destinations(agentId)
      .then((r) => { if (live) { setDestinations(r); setDestError(null) } })
      .catch((e) => { if (live) setDestError(e) })
    return () => { live = false }
  }, [agentId])

  const { starts: catalog, describe } = useDescribedStarts(declared, d, i18n.language)
  const addon = addonsOf(catalog).find((a) => a.id === d.start.addon)
  const canRemind = canRemindOf(d, catalog, sources)
  const does = d.does === 'remind' ? (canRemind ? 'remind' : 'ask') : d.does
  const fields = useMemo(() => draftFields(d, catalog), [d, catalog])

  const filtered = d.kind === 'webhook' || d.kind === 'changes'
  const picked = agents.find((a) => a.id === d.task.agentId)
  const pickedProject = projectOfAgent(picked, projects)
  const allowed = useMemo(() => allowedFolders(picked), [picked])
  const folderIssue = d.kind === 'file' ? folderProblem(d.task.folder, allowed) : ''
  useEffect(() => {
    if (d.kind !== 'file' || !allowed?.length || d.task.folder) return
    const folder = defaultFolder(picked)
    if (folder) setD((p) => ({ ...p, task: { ...p.task, folder } }))
  }, [d.kind, allowed, picked, d.task.folder])

  const options = useMemo(() => deliveryOptions(destinations, { keepable: false }), [destinations])
  const deliveryBody = deliveryPayload(delivery, deliveryChoice(null), { fromChat: false })

  const offset = d.watch.offset === 'none' ? t('chats:watch.none') : offsetWords(t, Number(d.watch.offset), 'chats:')
  const whenWords = {
    changes: addon ? t('automations.when.changes', { source: addon.title }) : t('automations.when.something'),
    webhook: t('automations.when.webhook'),
    schedule: t('automations.when.schedule'),
    file: t('automations.when.file', { folder: d.task.folder || '…' }),
  }[d.kind]
  const doWords = does === 'remind' ? t('automations.doing.remind', { offset }) : does === 'flow' ? t('automations.doing.flow')
    : picked ? t('automations.doing.agent', { agent: picked.name }) : t('automations.doing.ask')
  const sentence = t(d.conditions.length && filtered ? 'automations.sentenceIf' : 'automations.sentence', { when: whenWords, what: doWords })
  const named = t('automations.autoName', { when: whenWords, what: doWords })
  const autoName = (named.charAt(0).toLocaleUpperCase(i18n.language) + named.slice(1)).slice(0, 80)
  const secretBad = d.kind === 'webhook' && d.hook.mode === 'own' && d.hook.secret.length < MIN_SECRET
  const sample = d.data.sample

  const check = () => {
    if (d.kind === 'changes') {
      if (!d.start.addon) return t('automations.problem.source')
      const setup = setupProblem(d, catalog, does)
      if (setup?.oneType) return t('automations.problem.oneType')
      if (setup) return setup.pickType ? t('automations.problem.pickType') : t('automations.problem.setup', { name: setup.missing })
      if (does === 'remind' && watchProblem({ ...d.watch, source: d.start.addon }, sources)) return t('chats:watch.problemQuiet')
    }
    if (secretBad) return t('automations.problem.secret', { count: MIN_SECRET })
    if (d.kind === 'file' && folderIssue) return t(`jobs.edit.folder.${folderIssue}`, { folders: (allowed || []).join(', ') })
    if (does === 'ask' && !d.prompt.trim()) return t('automations.problem.prompt')
    return ''
  }

  const payload = () => triggerBody(d, {
    does, name: d.name.trim() || autoName, fields, delivery: does === 'ask' ? deliveryBody : null, event: setupEvent(d, catalog), starts: catalog,
    prompt: does === 'flow' ? t('automations.flow.prompt') : d.prompt.trim() || t('automations.remindPrompt'),
  })

  // A workflow starts from the new trigger: its start, and the agent chosen
  // as its first step when there is one. It is off until it is turned on in
  // the editor, and its trigger skips its runs until then.
  const makeWorkflow = (made) => workflowsApi.create({
    name: made.name, trigger_id: made.id, keep_details_seconds: 86400, limits: {}, acts: [],
    steps: [
      { id: 'start', kind: 'start', x: 0, y: 0, config_version: 1, config: {} },
      ...(d.task.agentId ? [{ id: 'agent1', kind: 'agent', x: COLUMN, y: 0, config_version: 1, config: { agent: d.task.agentId, instructions: d.prompt.trim() } }] : []),
    ],
    links: d.task.agentId ? [{ from: 'start', to: 'agent1' }] : [],
  })

  const save = async (e) => {
    e.preventDefault()
    const bad = check()
    if (bad) { setProblem(bad); return }
    setSaving(true)
    try {
      const made = await createAutomation(payload(), does === 'flow' ? makeWorkflow : null, chatTriggersApi)
      setTouched(false)
      if (d.kind === 'webhook') {
        setCreated({ trigger: made, secret: d.hook.mode === 'own' ? '' : made.secret })
      } else {
        addToast(t('automations.saved'), 'success')
        navigate(does === 'flow' ? `${editorPath(made.id)}?view=graph` : editorPath(made.id))
      }
    } catch (err) {
      setProblem(t('jobs.edit.saveFailed', { message: err.message }))
    } finally {
      setSaving(false)
    }
  }

  const back = <Link className="ag-back" to="/app/automations"><Icon name="arrow-left" /> {t('automations.title')}</Link>
  if (created) {
    return <Page width="medium" className="ag-page aj-page" data-testid="au-created"><Created made={created} who={d.hook.who} sample={sample} /></Page>
  }

  return (
    <Page width="medium" className="ag-page aj-page" data-testid="au-new">
      <UnsavedChangesGuard when={touched && !saving} />
      <form className="au-wizard" onSubmit={save} noValidate>
        {back}
        <PageHeader title={t('automations.new')} />
        <p className="au-sentence" data-testid="au-sentence">{sentence}</p>
        {catalogError && <LoadError title={t('automations.catalogFailed')} error={catalogError} onRetry={() => setAttempt((n) => n + 1)} />}
        {!catalog && !catalogError && <SkeletonRows count={3} />}

        <StartFields d={d} set={set} starts={catalog} sources={sources} folders={folders} allowed={allowed} folderIssue={folderIssue} fields={fields} noFiles={!!picked && filesOff(picked)} describe={describe} />

        <Section n={4} title={t('automations.step.what')} testId="au-do">
          <Choices name={t('automations.step.what')} value={does} onChange={(v) => set({ does: v })}
            options={[
              { id: 'ask', icon: 'robot', title: t('automations.do.ask.title'), text: t('automations.do.ask.text') },
              { id: 'remind', icon: 'clock', title: t('automations.do.remind.title'), text: t(canRemind ? 'automations.do.remind.text' : 'automations.do.remind.unavailable'), disabled: !canRemind },
              { id: 'flow', icon: 'nodes', title: t('automations.do.flow.title'), text: t('automations.do.flow.text') },
            ]} />
          {does === 'flow' && <p className="dk-hint" data-testid="au-flow-note">{t('automations.flow.note')}</p>}
          <div className="aj-form">
            <div className="dk-field">
              <label className="dk-label" htmlFor="au-agent">{t(does === 'flow' ? 'automations.flow.agent' : 'chats:triggersPage.agent')}</label>
              <span className="dk-select-wrap">
                <select id="au-agent" className="dk-select" value={d.task.agentId} onChange={(e) => setTask({ ...d.task, agentId: e.target.value })}>
                  <option value="">{t('jobs.edit.noAgent')}</option>
                  {agents.map((a) => <option key={a.id} value={a.id}>{agentLabel(a, projects, (name, project) => t('jobs.edit.agentInProject', { name, project }))}</option>)}
                </select>
              </span>
              {pickedProject && (
                <p className="dk-hint aj-agent-project" data-testid="aj-agent-project">
                  <ProjectChip project={pickedProject} testId="aj-agent-project-chip" /> {t('jobs.edit.projectAgentHint')}
                </p>
              )}
            </div>
            {does !== 'flow' && !picked?.model && (
              <div className="dk-field">
                <span className="dk-label">{t('jobs.edit.model')}</span>
                <ModelPicker variant="field" searchable value={d.task.model} onChange={(model) => setTask({ ...d.task, model })} capability={CAP_CHAT} />
              </div>
            )}
            {does === 'remind' && (
              <WatchFields watch={{ ...d.watch, source: d.start.addon }} zone={d.task.zone} sources={sources} onChange={(watch) => set({ watch })}
                onZone={(zone) => setTask({ ...d.task, zone })} />
            )}
            <div className="dk-field">
              <label className="dk-label" htmlFor="au-prompt">{t(does === 'remind' ? 'automations.note' : does === 'flow' ? 'automations.flow.instructions' : 'automations.prompt')}</label>
              <textarea id="au-prompt" className="dk-textarea" rows={4} value={d.prompt} onChange={(e) => set({ prompt: e.target.value })} />
            </div>
          </div>
        </Section>

        <div className="dk-field">
          <label className="dk-label" htmlFor="au-name">{t('jobs.edit.name')}</label>
          <input id="au-name" className="dk-input" value={d.name} maxLength={80} placeholder={autoName} onChange={(e) => set({ name: e.target.value })} />
        </div>
        <div className="dk-field aj-enabled">
          <Switch checked={d.enabled} onChange={() => set({ enabled: !d.enabled })} label={t('jobs.edit.enabled')} />
          <span className="dk-label">{t('jobs.edit.enabled')}</span>
        </div>

        <details data-testid="au-advanced">
          <summary>{t('automations.advanced')}</summary>
          <AdvancedSettings d={d} set={set} picked={picked} delivery={delivery} onDelivery={setDelivery} options={options}
            destinations={destinations} destError={destError} icons={icons} answer={does === 'ask'} onAgentAllowed={reloadAgents} />
        </details>

        {problem && <p className="dk-field-error" role="alert" data-testid="au-problem">{problem}</p>}
        <div className="ag-foot">
          <Button variant="ghost" onClick={() => navigate('/app/automations')}>{t('jobs.edit.discard')}</Button>
          <Button type="submit" variant="primary" icon="save" busy={saving} data-testid="au-save">{t('automations.save')}</Button>
        </div>
      </form>
    </Page>
  )
}

// A saved webhook: where to call it, the secret once, and a test request.
function Created({ made, who, sample }) {
  const { t } = useTranslation(['agents', 'chats'])
  const { trigger, secret } = made
  const url = hookUrl(trigger.hook_path, window.location.origin, apiUrl('').replace(/\/+$/, ''))
  const [test, setTest] = useState({ state: 'none' })
  const [error, setError] = useState('')
  const [kept, setKept] = useState(false)

  useEffect(() => {
    if (test.state !== 'waiting') return undefined
    let live = true
    const timer = setInterval(() => {
      automationsApi.sample(trigger.id).then((r) => { if (live) setTest(r) }).catch(() => {})
    }, 2000)
    return () => { live = false; clearInterval(timer) }
  }, [test.state, trigger.id])

  const run = (fn) => fn().then((r) => { setError(''); if (r) setTest(r) }).catch((e) => setError(e.message))
  const got = test.state === 'received' ? sampleFields(test.data) : []
  const keep = () => run(async () => {
    await chatTriggersApi.update(trigger.id, keepFieldsBody(trigger, got))
    setKept(true)
    await automationsApi.forgetSample(trigger.id)
    return null
  })

  return (
    <div className="au-wizard">
      <PageHeader title={t(trigger.enabled ? 'automations.created.on' : 'automations.created.off')} supporting={trigger.name} />
      <CopyRow label={t('automations.created.address')} value={url} />
      <Reach />
      {secret && (
        <>
          <CopyRow label={t('automations.secret.label')} value={secret} />
          <p className="dk-hint">{t('automations.created.shownOnce')}</p>
        </>
      )}
      <span className="dk-label">{t('automations.setup.title')}</span>
      <CallerSetup who={who} url={url} secret={secret} sample={sample} />
      <div className="aj-form" data-testid="au-test">
        {!trigger.enabled && <Callout tone="warn">{t('automations.created.offNote')}</Callout>}
        {test.state === 'none' && trigger.enabled && (
          <div><Button onClick={() => run(() => automationsApi.waitSample(trigger.id))} data-testid="au-wait">{t('automations.created.wait')}</Button></div>
        )}
        {test.state === 'waiting' && (
          <Callout tone="info" actions={<Button size="sm" onClick={() => run(async () => { await automationsApi.forgetSample(trigger.id); return { state: 'none' } })}>{t('automations.created.stop')}</Button>}>
            {t('automations.created.waiting')}
          </Callout>
        )}
        {test.state === 'received' && (
          <>
            <Callout tone="ok">{t('automations.created.received')}</Callout>
            <ul className="au-data-list">
              {got.map((f) => <li key={f.path}><code>{f.path}</code><span>{t(`automations.types.${f.type}`)} · {f.example.slice(0, 60)}</span></li>)}
            </ul>
            <div><Button onClick={keep} disabled={kept} data-testid="au-keep">{t(kept ? 'automations.created.kept' : 'automations.created.keep')}</Button></div>
          </>
        )}
        {error && <p className="dk-field-error" role="alert">{error}</p>}
      </div>
      <div className="ag-foot">
        <Button variant="primary" to={editorPath(trigger.id)} data-testid="au-done">{t('chats:event.form.done')}</Button>
      </div>
    </div>
  )
}
