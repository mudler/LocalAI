// The templates of the empty list of automations: each starts the wizard
// with a start and what to do already chosen. They use the built-in starts
// only (a schedule, a folder, a call), so they work with no add-on. No
// React, so a node test drives it.

/** The templates, in the order of the list. The words are in automations.templates.<id>. */
export const TEMPLATES = [
  { id: 'morning', icon: 'clock', kind: 'schedule', does: 'ask', schedule: { preset: 'weekdays', time: '08:00' } },
  { id: 'files', icon: 'folder', kind: 'file', does: 'ask' },
  { id: 'intake', icon: 'bolt', kind: 'webhook', does: 'flow' },
]

/** The draft d with the template id applied and prompt as what to do; an unknown id leaves d as it is. */
export function templateDraft(d, id, prompt) {
  const tpl = TEMPLATES.find((x) => x.id === id)
  if (!tpl) return d
  const task = tpl.schedule ? { ...d.task, schedule: { ...d.task.schedule, ...tpl.schedule } } : d.task
  return { ...d, kind: tpl.kind, does: tpl.does, prompt, task }
}
