// What the editor does with a stored automation: turn it on or off, run and
// test it, export it and delete it. Unsaved changes are saved first.
import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { automationsApi, chatTriggersApi, workflowsApi } from '../utils/api'
import { deleteAutomation, isOn, setOn } from '../utils/automationState'
import { automationFilename } from '../utils/automationFile'
import { downloadJSON } from '../utils/download'

const apis = { workflows: workflowsApi, triggers: chatTriggersApi }

export function useAutomationActions({ state, save, fail, setParam, t, addToast }) {
  const navigate = useNavigate()
  const { loaded, setLoaded, setD, touched, setTouched, setProblem } = state
  const trigger = loaded?.trigger || null
  const workflow = loaded?.workflow || null
  const [busy, setBusy] = useState('')
  const [tests, setTests] = useState({})
  const [deleting, setDeleting] = useState(false)
  const on = isOn(trigger, workflow)

  const toggle = async () => {
    setBusy('toggle')
    setProblem('')
    try {
      let wf = workflow
      if (touched) {
        wf = await save()
        if (wf === undefined) return
      }
      await setOn(trigger, wf, !on, apis)
      setLoaded((l) => ({
        ...l,
        workflow: wf ? { ...wf, enabled: !on } : l.workflow,
        trigger: l.trigger ? { ...l.trigger, enabled: !on } : null,
      }))
      setD((p) => ({ ...p, enabled: !on }))
    } catch (err) {
      fail(err)
    } finally {
      setBusy('')
    }
  }

  const testRun = async (input) => {
    setBusy('run')
    setProblem('')
    try {
      let wf = workflow
      if (touched) {
        wf = await save()
        if (wf === undefined) return
      }
      if (wf) {
        const r = await workflowsApi.run(wf.id, input)
        setParam({ tab: 'runs', run: r.id })
      } else {
        await chatTriggersApi.run(trigger.id)
        addToast(t('automations.editor.started'), 'success')
        setParam({ tab: 'runs', run: '' })
      }
    } catch (err) {
      fail(err)
    } finally {
      setBusy('')
    }
  }

  const testStep = async (sid) => {
    setTests((m) => ({ ...m, [sid]: { busy: true } }))
    try {
      let wf = workflow
      if (touched || !wf) wf = await save()
      if (!wf) { setTests((m) => ({ ...m, [sid]: {} })); return }
      const result = await workflowsApi.testStep(wf.id, sid)
      setTests((m) => ({ ...m, [sid]: { result } }))
    } catch (err) {
      setTests((m) => ({ ...m, [sid]: { error: err.message } }))
    }
  }

  // The file is what the server has: unsaved changes are saved first.
  const exportFile = async () => {
    try {
      let wf = workflow
      if (touched) {
        wf = await save()
        if (wf === undefined) return
      }
      const file = trigger ? await automationsApi.exportTrigger(trigger.id) : await automationsApi.exportWorkflow(wf.id)
      downloadJSON(automationFilename(file.name), file)
      addToast(t('automations.editor.exported'), 'info')
    } catch (err) {
      fail(err)
    }
  }

  const remove = async () => {
    try {
      await deleteAutomation(trigger, workflow, apis)
      setTouched(false)
      addToast(t('automations.editor.deleted'), 'success')
      navigate('/app/automations')
    } catch (err) {
      setDeleting(false)
      fail(err)
    }
  }

  return { on, busy, tests, deleting, setDeleting, toggle, testRun, testStep, exportFile, remove }
}
