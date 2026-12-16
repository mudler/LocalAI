// What the list, the wizard and the editor do to a saved automation: its
// trigger and the workflow bound to it. The api objects are arguments, so a
// node test drives these.

/**
 * Creates the trigger of a new automation, then what goes with it. When the
 * second part fails the trigger is removed: it would stay on with a
 * placeholder prompt, and saving again would make a second one.
 */
export async function createAutomation(body, then, triggers) {
  const made = await triggers.create(body)
  if (!then) return made
  try {
    await then(made)
  } catch (err) {
    // The first error is the one to report.
    await triggers.remove(made.id).catch(() => {})
    throw err
  }
  return made
}

/** Removes an automation: its workflow, then its trigger. Either may be null. */
export async function deleteAutomation(trigger, workflow, apis) {
  if (workflow) await apis.workflows.remove(workflow.id)
  if (trigger) await apis.triggers.remove(trigger.id)
}

/** Whether an automation is on: its trigger and its workflow, as far as it has them. */
export function isOn(trigger, workflow) {
  return workflow ? !!workflow.enabled && (!trigger || !!trigger.enabled) : !!trigger?.enabled
}

/** Turns an automation on or off: its workflow, then its trigger if that has to change. */
export async function setOn(trigger, workflow, on, apis) {
  if (workflow) await apis.workflows[on ? 'enable' : 'disable'](workflow.id)
  if (trigger && !!trigger.enabled !== on) await apis.triggers[on ? 'enable' : 'disable'](trigger.id)
}
