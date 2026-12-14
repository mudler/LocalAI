import { useEffect, useState } from 'react'
import { chatProjectsApi } from '../utils/api'
import { attachedOf, hasAttached } from '../utils/projectAttached'

// The lists a project attaches, for the Tools and Skills menus of a chat or an
// agent in that project. Read best effort: with no project, or a failed read,
// the menus show no project mark and the server still applies the attachment.
// Returns null until there is something attached.
export function useProjectAttached(projectId) {
  return useProjectAttachedRead(projectId).attached
}

// The same read for a caller that must not guess: known is true once the
// answer for this project is here, failed when it could not be read.
export function useProjectAttachedRead(projectId) {
  const [state, setState] = useState({ id: '', attached: null, failed: false })
  useEffect(() => {
    if (!projectId) { setState({ id: '', attached: null, failed: false }); return undefined }
    let live = true
    chatProjectsApi.get(projectId)
      .then((p) => { if (live) { const a = attachedOf(p); setState({ id: projectId, attached: hasAttached(a) ? a : null, failed: false }) } })
      .catch(() => { if (live) setState({ id: projectId, attached: null, failed: true }) })
    return () => { live = false }
  }, [projectId])
  const mine = Boolean(projectId) && state.id === projectId
  return { attached: mine ? state.attached : null, known: !projectId || (mine && !state.failed), failed: mine && state.failed }
}
