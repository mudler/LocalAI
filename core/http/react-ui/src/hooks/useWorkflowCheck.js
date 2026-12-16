// What the server says about the workflow being edited, before it is saved:
// its problems and, for each step, whether it asks a person first (only
// when its approval is on) and whether it can send or delete. The editor asks again a moment after each change, so the
// approval of a step follows the server's rules, not a copy of them.
import { useEffect, useRef, useState } from 'react'
import { workflowsApi } from '../utils/api'

const WAIT_MS = 400

function approvalsOf(steps) {
  const out = {}
  for (const s of steps || []) out[s.id] = { state: s.approval || '', risky: !!s.risky }
  return out
}

// body is the workflow write of the doc (workflowWrite), or null when there
// is nothing to check (a one-step automation). saved is the stored workflow.
export function useWorkflowCheck(body, saved) {
  const [checked, setChecked] = useState(() => ({ approvals: approvalsOf(saved?.steps), problems: null }))
  const key = body ? JSON.stringify(body) : ''
  const seq = useRef(0)
  useEffect(() => {
    // A save answers with the server's view of what it stored.
    setChecked((c) => ({ ...c, approvals: { ...c.approvals, ...approvalsOf(saved?.steps) } }))
  }, [saved])
  useEffect(() => {
    if (!key) return undefined
    const n = ++seq.current
    const timer = setTimeout(() => {
      workflowsApi.check({ ...JSON.parse(key), id: saved?.id || undefined })
        .then((wf) => {
          if (n !== seq.current) return
          setChecked({ approvals: approvalsOf(wf.steps), problems: wf.problems || [] })
        })
        .catch(() => {})
    }, WAIT_MS)
    return () => clearTimeout(timer)
  }, [key, saved?.id])
  return checked
}
