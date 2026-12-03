// The automations that use an agent, as GET /api/chats/agents/{id}/automations
// lists them. No React, so a node test drives it.
import { editorPath, workflowEditorPath } from '../../utils/automationGraph.js'

/** Where an automation that uses an agent opens: the editor of its trigger, or of its workflow. */
export function automationHref(a) {
  return a.trigger_id ? editorPath(a.trigger_id) : workflowEditorPath(a.id)
}
