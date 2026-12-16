// The automation of the editor: loading it, the edits not saved yet, and
// saving them.
import { useCallback, useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { automationsApi, chatTriggersApi, workflowsApi } from '../utils/api'
import { deliveryChoice, deliveryPayload } from '../utils/triggerDelivery'
import { draftFromTrigger, emptyDraft, setupEvent, triggerBody } from '../utils/automationDraft'
import { docFromTrigger, docFromWorkflow, singleStep, withReminders, workflowEditorPath, workflowWrite } from '../utils/automationGraph'
import { kindOf } from '../components/automations/nodes/registry'
import { problemText } from '../components/automations/editor/bits'

export function useAutomationDoc({ id, wid, language }) {
  const [loaded, setLoaded] = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [attempt, setAttempt] = useState(0)
  const [d, setD] = useState(emptyDraft)
  const [doc, setDoc] = useState({ steps: [], links: [] })
  const [meta, setMetaState] = useState({ name: '' })
  const [touched, setTouched] = useState(false)
  const [delivery, setDelivery] = useState(() => deliveryChoice(null))
  const [saving, setSaving] = useState(false)
  const [problem, setProblem] = useState('')
  const [serverProblems, setServerProblems] = useState([])

  useEffect(() => {
    let live = true
    setLoadError(null)
    Promise.all([
      // Without the catalog the editor still opens: the agents come from
      // the agents list, and the add-on starts and tools are missing.
      automationsApi.catalog(language).catch((e) => ({ starts: [], actions: [], agents: null, error: e })),
      id ? chatTriggersApi.list() : Promise.resolve({ triggers: [] }),
      workflowsApi.list().catch(() => ({ workflows: [] })),
    ]).then(([cat, trs, wfs]) => {
      if (!live) return
      const tr = id ? (trs.triggers || []).find((x) => x.id === id) : null
      const wf = (wfs.workflows || []).find((w) => (wid ? w.id === wid : tr && w.trigger_id === tr.id)) || null
      if ((id && !tr) || (wid && !wf)) { setLoaded({ missing: true }); return }
      const starts = cat.starts || []
      const draft = tr ? draftFromTrigger(tr, starts) : emptyDraft()
      let nextDoc = wf ? docFromWorkflow(wf) : docFromTrigger(tr)
      if (wf && tr?.watch) nextDoc = withReminders(nextDoc)
      setD(draft)
      setDoc(nextDoc)
      setMetaState({
        name: wf?.name || tr?.name || '', description: wf?.description || '', version: wf?.version || 0, trigger_id: tr?.id || '', project_id: wf?.project_id || '',
        limits: wf?.limits || {}, acts: wf?.acts || [], keep_details_seconds: wf?.keep_details_seconds ?? 86400,
      })
      setDelivery(deliveryChoice(tr))
      setServerProblems(wf?.problems || [])
      setTouched(false)
      setLoaded({ catalog: { starts, actions: cat.actions || [], agents: cat.agents, limits: cat.limits }, catalogError: cat.error || null, trigger: tr, workflow: wf })
    }).catch((e) => { if (live) setLoadError(e) })
    return () => { live = false }
  }, [id, wid, language, attempt])

  const set = useCallback((patch) => { setTouched(true); setProblem(''); setD((p) => ({ ...p, ...patch })) }, [])
  const setMeta = (patch) => { setTouched(true); setMetaState((m) => ({ ...m, ...patch })) }

  const reload = () => setAttempt((n) => n + 1)

  return {
    loaded, setLoaded, loadError, reload, d, set, setD, doc, setDoc, meta, setMeta, setMetaState,
    touched, setTouched, delivery, setDelivery, saving, setSaving, problem, setProblem, serverProblems, setServerProblems,
  }
}

// Saving what useAutomationDoc holds. problems, simple, fields, catalog and
// ctx are what the editor made of it; fail puts the error of any request on
// the page.
export function useSaveAutomation({ state, wid, problems, simple, fields, catalog, ctx, titleOf, t, addToast }) {
  const navigate = useNavigate()
  const {
    loaded, setLoaded, d, doc, meta, setMetaState, setTouched, delivery, setDelivery, setSaving, setProblem, setServerProblems,
  } = state
  const trigger = loaded?.trigger || null
  const workflow = loaded?.workflow || null

  const fail = (err) => {
    if (err?.body?.problems?.length) {
      setServerProblems(err.body.problems)
      setProblem(t('automations.editor.hasProblems'))
    } else if (err?.status === 409) {
      setProblem(t('automations.editor.conflict'))
    } else {
      setProblem(t('jobs.edit.saveFailed', { message: err?.message || '' }))
    }
  }

  // Saves the trigger, then the workflow when there is one or the graph
  // needs one. Returns the saved workflow, or null.
  const save = async () => {
    const bad = problems.find((p) => p.blocking || p.code === 'local.secret' || p.code === 'local.folder' || p.code === 'local.setup' || p.code === 'local.pick_type' || p.code === 'local.one_type')
    if (bad) { setProblem(problemText(bad, t, titleOf)); return undefined }
    // A live one-step automation becomes a workflow only when the workflow
    // can run: the server turns it on in the same save or refuses it, so the
    // trigger never skips its events behind a workflow that is off.
    if (trigger?.enabled && !workflow && !simple && problems.length) { setProblem(t('automations.editor.fixFirst')); return undefined }
    setSaving(true)
    setProblem('')
    try {
      const name = meta.name.trim() || trigger?.name || t('automations.untitled')
      let tr = trigger
      if (trigger) {
        const step = simple ? singleStep(doc) : null
        const own = step ? kindOf(step.kind).triggerTask?.(step) : null
        const does = d.does === 'remind' ? 'remind' : simple ? 'ask' : 'flow'
        const task = own ? { ...d.task, agentId: own.agentId || '', model: own.model } : d.task
        const prompt = does === 'flow' ? (trigger.prompt || t('automations.flow.prompt'))
          : own ? own.prompt : d.prompt.trim() || t('automations.remindPrompt')
        const body = triggerBody({ ...d, task, enabled: trigger.enabled }, {
          does, name, prompt, fields, event: setupEvent(d, catalog?.starts), starts: catalog?.starts,
          delivery: does === 'ask' ? deliveryPayload(delivery, deliveryChoice(trigger), { fromChat: !!trigger.source_chat_id }) : null,
        })
        tr = await chatTriggersApi.update(trigger.id, body)
      }
      let wf = workflow
      if (!simple) {
        const body = workflowWrite(doc, { ...meta, name, trigger_id: trigger?.id }, ctx)
        const res = workflow ? await workflowsApi.update(workflow.id, body) : await workflowsApi.create(body)
        wf = res.workflow
        setServerProblems(wf.problems || [])
        setMetaState((m) => ({ ...m, version: wf.version }))
      }
      setLoaded((l) => ({ ...l, trigger: tr || l.trigger, workflow: wf }))
      if (tr) setDelivery(deliveryChoice(tr))
      setTouched(false)
      addToast(t('automations.editor.saved'), 'success')
      if (wid && wf && wf.id !== wid) navigate(workflowEditorPath(wf.id), { replace: true })
      return wf
    } catch (err) {
      fail(err)
      return undefined
    } finally {
      setSaving(false)
    }
  }

  return { save, fail }
}
