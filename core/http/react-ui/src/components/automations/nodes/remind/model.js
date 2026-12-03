// The reminders of a watch. It is no step of a workflow: a watch keeps its
// reminders, and a workflow on the same start runs beside them. The editor
// draws it after the start so a watch reads like every other automation.
export default {
  kind: 'remind',
  icon: 'clock',
  label: 'automations.kinds.remind',
  removable: false,
  local: true,
  fromTrigger: (trigger) => (trigger.watch ? {} : null),
  oneStep: () => true,
  ports: () => ({ takes: [], gives: [] }),
}
